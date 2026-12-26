package acl_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmacl "github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accFolderConfig is a shared folder with the folder acl in it, plus body.
func accFolderConfig(share, volume, body string) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  deletion_protection = false
}

resource "synology_filestation_folder" "acl" {
  path                = "/${synology_share.test.name}/acl"
  deletion_protection = false
}
`, share, volume) + body)
}

func accACLConfig(share, volume string, inherit bool, entries string) string {
	return accFolderConfig(share, volume, fmt.Sprintf(`
resource "synology_acl" "test" {
  path           = synology_filestation_folder.acl.path
  inherit_parent = %t
  entries        = [%s]
}

data "synology_acl" "test" {
  path       = synology_acl.test.path
}

data "synology_share_permissions" "test" {
  share      = synology_share.test.name
  depends_on = [synology_acl.test]
}
`, inherit, entries))
}

// accEntry is an entry that applies to the folder and everything below it.
func accEntry(ownerType, name string, perms ...string) dsmacl.Entry {
	e := dsmacl.Entry{
		OwnerType: ownerType, OwnerName: name, Permissions: map[string]bool{},
		ChildFiles: true, ChildFolders: true, ThisFolder: true, AllDescendants: true,
	}
	for _, p := range perms {
		e.Permissions[p] = true
	}

	return e
}

// dsmEntries checks the explicit entries DSM holds on the path, in any order,
// and whether it inherits.
func dsmEntries(c *client.Client, realPath string, inherit bool, want ...dsmacl.Entry) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := dsmacl.Get(context.Background(), c, realPath)
		if err != nil {
			return err
		}

		if !dsmacl.SameSet(got.Explicit(), want) || got.Inherited != inherit {
			return fmt.Errorf("DSM holds %+v, inherit %t; want %+v, inherit %t", got.Explicit(), got.Inherited, want, inherit)
		}

		return nil
	}
}

// TestAccACL writes the ACL of a folder inside a tfacc- shared folder:
// inheriting with one entry, then without inheritance with two (one deny),
// import, and the data sources. The shared folder's own permissions stay
// readable, without custom rows.
func TestAccACL(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares, acctest.Users)
	volume := acctest.ShareVolume(t, c)
	share, usr := acctest.Prefix+token, acctest.Prefix+token+"-u"
	realPath := volume + "/" + share + "/acl"

	if err := dsmuser.Create(context.Background(), c, usr, dsmuser.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	read := fmt.Sprintf(`
    {
      principal_type = "user"
      principal      = %q
      type           = "allow"
      permissions    = ["read_data", "exe_file", "read_attr", "read_ext_attr", "read_perm"]
    },
`, usr)

	two := fmt.Sprintf(`
    {
      principal_type = "user"
      principal      = %q
      type           = "deny"
      permissions    = ["delete", "delete_sub"]
      applies_to     = ["child_files", "child_folders"]
      no_propagate   = true
    },
    {
      principal_type = "group"
      principal      = "administrators"
      type           = "allow"
      permissions    = ["read_data", "write_data", "exe_file", "append_data", "delete", "delete_sub", "read_attr", "write_attr", "read_ext_attr", "write_ext_attr", "read_perm", "change_perm", "take_ownership"]
    },
`, usr)

	allowRead := accEntry(dsmacl.OwnerUser, usr, "read_data", "exe_file", "read_attr", "read_ext_attr", "read_perm")

	denyDelete := accEntry(dsmacl.OwnerUser, usr, "delete", "delete_sub")
	denyDelete.Deny, denyDelete.ThisFolder, denyDelete.AllDescendants = true, false, false

	allowAdmins := accEntry(dsmacl.OwnerGroup, "administrators", dsmacl.Permissions...)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accACLConfig(share, volume, true, read),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmEntries(c, realPath, true, allowRead),
					resource.TestCheckResourceAttr("synology_acl.test", "real_path", realPath),
					resource.TestCheckResourceAttr("data.synology_acl.test", "entries.0.level", "0"),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_acl.test", "entries.*",
						map[string]string{"principal": "administrators", "level": "1"}),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_share_permissions.test", "groups.*",
						map[string]string{"name": "administrators", "access": "read_write", "custom": "false"}),
				),
			},
			{
				Config: accACLConfig(share, volume, false, two),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmEntries(c, realPath, false, denyDelete, allowAdmins),
					resource.TestCheckResourceAttr("data.synology_acl.test", "inherit_parent", "false"),
					resource.TestCheckResourceAttr("data.synology_acl.test", "entries.#", "2"),
				),
			},
			{
				ResourceName:      "synology_acl.test",
				ImportState:       true,
				ImportStateId:     "/" + share + "/acl",
				ImportStateVerify: true,
			},
			{
				Config:          accACLConfig(share, volume, false, two),
				ResourceName:    "synology_acl.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// TestAccACLCreateInheritance creates the ACL of a folder inside a tfacc- shared
// folder with an inherit_parent that differs from what the folder has, both
// ways, and changes it with an update. The administrators entry stays, so the
// account the test signs in with keeps its access. Left unset, inherit_parent
// refuses a folder that does not inherit.
func TestAccACLCreateInheritance(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	share := acctest.Prefix + token
	realPath := volume + "/" + share + "/acl"

	const admins = `
    {
      principal_type = "group"
      principal      = "administrators"
      type           = "allow"
      permissions    = ["read_data", "write_data", "exe_file", "append_data", "delete", "delete_sub", "read_attr", "write_attr", "read_ext_attr", "write_ext_attr", "read_perm", "change_perm", "take_ownership"]
    },
`

	allowAdmins := accEntry(dsmacl.OwnerGroup, "administrators", dsmacl.Permissions...)

	written := func(inherit bool) resource.TestStep {
		return resource.TestStep{
			Config: accACLConfig(share, volume, inherit, admins),
			Check: resource.ComposeAggregateTestCheckFunc(
				dsmEntries(c, realPath, inherit, allowAdmins),
				resource.TestCheckResourceAttr("synology_acl.test", "inherit_parent", fmt.Sprint(inherit)),
			),
		}
	}

	// Destroying the ACL forgets it: the folder keeps the entry and its
	// inheritance, and the next create finds them.
	forgotten := resource.TestStep{
		Config: accFolderConfig(share, volume, ""),
		Check:  dsmEntries(c, realPath, false, allowAdmins),
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			// A new folder inherits: the create switches it off, the
			// updates on and off again.
			written(false),
			written(true),
			written(false),
			forgotten,
			{
				Config: accFolderConfig(share, volume, fmt.Sprintf(`
resource "synology_acl" "test" {
  path    = synology_filestation_folder.acl.path
  entries = [%s]
}
`, admins)),
				ExpectError: regexp.MustCompile(`(?s)Path inherits differently.*inherit_parent.*import[[:space:]]+block`),
			},
			// The refused create left the folder as it was.
			forgotten,
			// The create switches inheritance on.
			written(true),
		},
	})
}

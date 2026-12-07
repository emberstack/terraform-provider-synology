package acl_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmacl "github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accACLConfig(share, volume string, inherit bool, entries string) string {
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
`, share, volume, inherit, entries))
}

// dsmEntries checks the explicit entries DSM holds on the path, as
// type:name:kind in any order, and whether it inherits.
func dsmEntries(c *client.Client, real string, inherit bool, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := dsmacl.Get(context.Background(), c, real)
		if err != nil {
			return err
		}

		have := map[string]bool{}
		for _, e := range got.Explicit() {
			kind := "allow"
			if e.Deny {
				kind = "deny"
			}

			have[e.OwnerType+":"+e.OwnerName+":"+kind] = true
		}

		for _, w := range want {
			if !have[w] {
				return fmt.Errorf("DSM's explicit entries %v lack %s", have, w)
			}
		}

		if len(have) != len(want) || got.Inherited != inherit {
			return fmt.Errorf("DSM holds %v, inherit %t; want %v, inherit %t", have, got.Inherited, want, inherit)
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
	real := volume + "/" + share + "/acl"

	if err := dsmuser.Create(context.Background(), c, usr, client.NewSecret("Tf#"+token+token), "", ""); err != nil {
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

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accACLConfig(share, volume, true, read),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmEntries(c, real, true, "user:"+usr+":allow"),
					resource.TestCheckResourceAttr("synology_acl.test", "real_path", real),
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
					dsmEntries(c, real, false, "user:"+usr+":deny", "group:administrators:allow"),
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

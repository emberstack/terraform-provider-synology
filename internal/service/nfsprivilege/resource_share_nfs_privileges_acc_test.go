package nfsprivilege_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmnfsprivilege "github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accRules are two rules with AUTH_SYS only: Kerberos flavours need NFS
// Kerberos settings the test DSM does not have.
const accRules = `
    {
      client = "192.0.2.0/24"
      access = "read_write"
    },
    {
      client                    = "*.example.com"
      access                    = "read_only"
      squash                    = "all_to_guest"
      async                     = false
      allow_nonprivileged_ports = true
      cross_mount               = true
    },
`

func accNFSConfig(share, volume, rules string) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  deletion_protection = false
}

resource "synology_share_nfs_privileges" "test" {
  share = synology_share.test.name
  rules = [%s]
}

data "synology_share_nfs_privileges" "test" {
  share      = synology_share.test.name
  depends_on = [synology_share_nfs_privileges.test]
}
`, share, volume, rules))
}

// dsmNFS checks DSM's rules, in order, as client:privilege:squash.
func dsmNFS(c *client.Client, share string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		rules, err := dsmnfsprivilege.Load(context.Background(), c, share)
		if err != nil {
			return err
		}

		got := make([]string, 0, len(rules))
		for _, r := range rules {
			got = append(got, r.Client+":"+r.Privilege+":"+r.RootSquash)
		}

		if fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM holds rules %v, want %v", got, want)
		}

		return nil
	}
}

// TestAccShareNFSPrivileges writes, reorders, empties and imports the NFS
// rules of a tfacc- shared folder. DSM keeps NFS rules whether the NFS
// service runs or not, so the test leaves the service as it is.
func TestAccShareNFSPrivileges(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)

	volume := acctest.ShareVolume(t, c)
	share := acctest.Prefix + token

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accNFSConfig(share, volume, accRules),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmNFS(c, share, "192.0.2.0/24:rw:root", "*.example.com:ro:all_guest"),
					resource.TestCheckResourceAttr("data.synology_share_nfs_privileges.test", "rules.#", "2"),
					resource.TestCheckResourceAttr("data.synology_share_nfs_privileges.test", "rules.1.squash", "all_to_guest"),
					resource.TestCheckResourceAttr("data.synology_share_nfs_privileges.test", "rules.1.security.#", "1"),
					resource.TestCheckResourceAttr("data.synology_share_nfs_privileges.test", "rules.1.cross_mount", "true"),
				),
			},
			{
				Config: accNFSConfig(share, volume, `
    {
      client = "*.example.com"
      access = "read_write"
      squash = "root_to_admin"
    },
    {
      client = "192.0.2.0/24"
      access = "read_write"
    },
`),
				Check: dsmNFS(c, share, "*.example.com:rw:admin", "192.0.2.0/24:rw:root"),
			},
			{
				ResourceName:      "synology_share_nfs_privileges.test",
				ImportState:       true,
				ImportStateId:     share,
				ImportStateVerify: true,
			},
			{
				Config: accNFSConfig(share, volume, ``),
				Check:  dsmNFS(c, share),
			},
			{
				Config: accNFSConfig(share, volume, accRules),
			},
			{
				// Destroying the resource removes every rule.
				Config: acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  deletion_protection = false
}
`, share, volume)),
				Check: dsmNFS(c, share),
			},
		},
	})
}

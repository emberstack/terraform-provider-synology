package share_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accSettingsConfig(name, volume, settings string) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  deletion_protection = false
%s
}
`, name, volume, settings))
}

// dsmShows reads the shared folder with the test's own client.
func dsmShows(c *client.Client, name string, check func(dsmshare.Share) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		sh, found, err := dsmshare.Find(context.Background(), c, name)
		if err != nil || !found {
			return fmt.Errorf("shared folder %s: found %v, %v", name, found, err)
		}

		return check(sh)
	}
}

// TestAccShareSettings runs the optional settings of synology_share on a
// tfacc- shared folder: created with them, changed in place, copy-on-write
// turned off, import, and a volume DSM does not have.
func TestAccShareSettings(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	name := acctest.Prefix + token

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			if _, found, err := dsmshare.Find(context.Background(), c, name); err != nil || found {
				return fmt.Errorf("shared folder %s: found %v, %v", name, found, err)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: accSettingsConfig(name, volume, `
  hide_unreadable = true
  copy_on_write   = true
  quota_mb        = 1024
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "compression", "false"),
					dsmShows(c, name, func(sh dsmshare.Share) error {
						if !dsmtrue(sh.HideUnreadable) || !dsmtrue(sh.CopyOnWrite) || sh.QuotaMB == nil || *sh.QuotaMB != 1024 {
							return fmt.Errorf("DSM shows %+v", sh)
						}
						return nil
					}),
				),
			},
			{
				Config: accSettingsConfig(name, volume, `
  hide_unreadable = false
  copy_on_write   = true
  compression     = true
  quota_mb        = 2048
`),
				Check: dsmShows(c, name, func(sh dsmshare.Share) error {
					if dsmtrue(sh.HideUnreadable) || !dsmtrue(sh.Compression) || *sh.QuotaMB != 2048 || sh.Busy() {
						return fmt.Errorf("DSM shows %+v", sh)
					}
					return nil
				}),
			},
			{
				Config: accSettingsConfig(name, volume, `
  compression = false
  quota_mb    = 0
`),
				Check: dsmShows(c, name, func(sh dsmshare.Share) error {
					if dsmtrue(sh.Compression) || *sh.QuotaMB != 0 || !dsmtrue(sh.CopyOnWrite) {
						return fmt.Errorf("DSM shows %+v", sh)
					}
					return nil
				}),
			},
			{
				// A background task on DSM, which the update waits out.
				Config: accSettingsConfig(name, volume, `  copy_on_write = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "copy_on_write", "false"),
					dsmShows(c, name, func(sh dsmshare.Share) error {
						if sh.CopyOnWrite == nil || *sh.CopyOnWrite || sh.Busy() {
							return fmt.Errorf("DSM shows %+v", sh)
						}
						return nil
					}),
				),
			},
			{
				ResourceName:            "synology_share.test",
				ImportState:             true,
				ImportStateId:           name,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				// A volume DSM does not have is refused at plan time, before
				// anything is written.
				Config: accSettingsConfig(name, volume, ``) + fmt.Sprintf(`
resource "synology_share" "elsewhere" {
  name   = %q
  volume = "/volume99"
}
`, name+"-elsewhere"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Volume not found`),
			},
		},
	})
}

func dsmtrue(p *bool) bool { return p != nil && *p }

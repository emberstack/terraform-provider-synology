package share_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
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
// tfacc- shared folder: created with them, changed in place, a refused
// copy-on-write change, import, and a volume DSM does not have.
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
				Config:      accSettingsConfig(name, volume, `  copy_on_write = false`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Changing copy-on-write is not supported`),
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

// TestAccShareDataSources reads a tfacc- shared folder through every
// shared-folder data source.
func TestAccShareDataSources(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	name := acctest.Prefix + token

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: accSettingsConfig(name, volume, `  quota_mb = 512`) + `
data "synology_share" "test" {
  name = synology_share.test.name
}

data "synology_shares" "all" {
  depends_on = [synology_share.test]
}

data "synology_share_permissions" "test" {
  share = synology_share.test.name
}

data "synology_share_snapshots" "test" {
  share = synology_share.test.name
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrPair("data.synology_share.test", "uuid", "synology_share.test", "uuid"),
				resource.TestCheckResourceAttr("data.synology_share.test", "quota_mb", "512"),
				resource.TestCheckResourceAttr("data.synology_share.test", "copy_on_write", "true"),
				resource.TestCheckResourceAttr("data.synology_share.test", "acl_mode", "true"),
				resource.TestCheckResourceAttr("data.synology_share.test", "encrypted", "false"),
				resource.TestCheckResourceAttr("data.synology_share.test", "worm_mode", "normal"),
				resource.TestCheckResourceAttr("data.synology_share.test", "missing", "false"),
				resource.TestCheckResourceAttr("data.synology_share.test", "quota_status", "v2"),
				resource.TestCheckResourceAttrSet("data.synology_shares.all", "shares.#"),
				resource.TestCheckTypeSetElemNestedAttrs("data.synology_share_permissions.test", "groups.*",
					map[string]string{"name": "administrators", "access": "read_write", "custom": "false"}),
				resource.TestCheckResourceAttr("data.synology_share_snapshots.test", "snapshots.#", "0"),
				resource.TestCheckResourceAttrSet("data.synology_share_snapshots.test", "browsing_enabled"),
			),
		}},
	})
}

// TestAccShareActions empties a tfacc- shared folder's recycle bin and writes
// a permission report into it.
func TestAccShareActions(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	name := acctest.Prefix + token
	ctx := context.Background()

	share := accSettingsConfig(name, volume, `  recycle_bin = true`)

	var before int

	count := func(folder string, check func(int) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			n, err := dsmfilestation.Count(ctx, c, folder)
			if err != nil {
				return fmt.Errorf("counting %s: %w", folder, err)
			}

			return check(n)
		}
	}

	trigger := func(action, body, input string) string {
		return fmt.Sprintf(`
action %q "this" {
  config {
%s
  }
}

resource "terraform_data" %q {
  input = %q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.%s.this]
    }
  }
}
`, action, body, strings.TrimPrefix(action, "synology_"), input, action)
	}

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: share,
				Check: func(*terraform.State) error {
					// A file deleted through File Station lands in #recycle.
					if _, err := dsmfilestation.Upload(ctx, c, "/"+name+"/old.txt", []byte("old"), false, false); err != nil {
						return err
					}

					return dsmfilestation.Delete(ctx, c, "/"+name+"/old.txt")
				},
			},
			{
				PreConfig: func() {
					if _, found, err := dsmfilestation.Stat(ctx, c, "/"+name+"/#recycle/old.txt"); err != nil || !found {
						t.Fatalf("the deleted file is not in the recycle bin (%v); the test needs it there", err)
					}
				},
				Config: share + trigger("synology_share_recycle_bin_empty", `    share = synology_share.test.name`, "1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					// DSM keeps its desktop.ini in #recycle.
					func(*terraform.State) error {
						if _, found, err := dsmfilestation.Stat(ctx, c, "/"+name+"/#recycle/old.txt"); err != nil || found {
							return fmt.Errorf("the deleted file is still in the recycle bin (%v)", err)
						}
						return nil
					},
					count("/"+name, func(n int) error { before = n; return nil }),
				),
			},
			{
				Config: share + trigger("synology_share_permission_report", `    shares    = [synology_share.test.name]
    save_path = "/${synology_share.test.name}"`, "1"),
				Check: count("/"+name, func(n int) error {
					if n != before+1 {
						return fmt.Errorf("the shared folder holds %d entries, %d before the report; want one more", n, before)
					}
					return nil
				}),
			},
		},
	})
}

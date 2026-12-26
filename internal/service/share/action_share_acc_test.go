package share_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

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

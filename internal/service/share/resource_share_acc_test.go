package share_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accShareConfig(name, volume, description string, hidden, recycleBin, adminOnly bool) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                   = %q
  volume                 = %q
  description            = %q
  hidden                 = %t
  recycle_bin            = %t
  recycle_bin_admin_only = %t
  deletion_protection    = false
}
`, name, volume, description, hidden, recycleBin, adminOnly))
}

// TestAccShare runs the synology_share lifecycle on an empty tfacc- shared
// folder it creates and deletes.
func TestAccShare(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	name := acctest.Prefix + token

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			_, found, err := dsmshare.Find(context.Background(), c, name)
			if err != nil {
				return err
			}

			if found {
				return fmt.Errorf("shared folder %s still exists", name)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: accShareConfig(name, volume, "created by an acceptance test", false, true, true),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "recycle_bin_admin_only", "true"),
					resource.TestCheckResourceAttr("synology_share.test", "name", name),
					resource.TestCheckResourceAttr("synology_share.test", "volume", volume),
					resource.TestCheckResourceAttr("synology_share.test", "description", "created by an acceptance test"),
					resource.TestCheckResourceAttr("synology_share.test", "recycle_bin", "true"),
					resource.TestCheckResourceAttrSet("synology_share.test", "uuid"),
				),
			},
			{
				Config: accShareConfig(name, volume, "", true, false, false),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "recycle_bin_admin_only", "false"),
					resource.TestCheckResourceAttr("synology_share.test", "description", ""),
					resource.TestCheckResourceAttr("synology_share.test", "hidden", "true"),
					resource.TestCheckResourceAttr("synology_share.test", "recycle_bin", "false"),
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
				Config: fmt.Sprintf("provider \"synology\" {}\n\nresource \"synology_share\" \"test\" {\n  name        = %q\n  volume      = %q\n  hidden      = true\n  recycle_bin = false\n}\n",
					name, volume),
				ResourceName:    "synology_share.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

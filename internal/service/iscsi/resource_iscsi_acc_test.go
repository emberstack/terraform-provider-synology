package iscsi_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccISCSI runs a thin LUN and a CHAP target that presents it through
// their lifecycle: create, grow, import, unmap and delete.
func TestAccISCSI(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ISCSILUNs)
	volume := acctest.ShareVolume(t, c)
	lunName, targetName := acctest.Prefix+token+"-l", acctest.Prefix+token+"-t"
	iqn := "iqn.2000-01.com.example:" + targetName

	config := func(size int64, mapped string, password int) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_iscsi_lun" "test" {
  name                = %q
  location            = %q
  size_bytes          = %d
  description         = "created by an acceptance test"
  deletion_protection = false
}

resource "synology_iscsi_target" "test" {
  name                     = %q
  iqn                      = %q
  chap_user                = "tfaccuser"
  chap_password_wo         = "Tfacc-chap-%02d"
  chap_password_wo_version = %d
  lun_uuids                = %s
}

data "synology_iscsi_luns" "all" {
  depends_on = [synology_iscsi_target.test]
}

data "synology_iscsi_targets" "all" {
  depends_on = [synology_iscsi_target.test]
}
`, lunName, volume, size, targetName, iqn, password, password, mapped))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			ctx := context.Background()

			if _, found, err := dsmiscsi.FindTarget(ctx, c, targetName); err != nil || found {
				return fmt.Errorf("target %s still exists (%v)", targetName, err)
			}

			if _, found, err := dsmiscsi.FindLUN(ctx, c, lunName); err != nil || found {
				return fmt.Errorf("LUN %s still exists (%v)", lunName, err)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(gib, "[synology_iscsi_lun.test.uuid]", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_iscsi_lun.test", "type", "BLUN"),
					resource.TestCheckResourceAttr("synology_iscsi_lun.test", "size_bytes", fmt.Sprint(gib)),
					resource.TestCheckResourceAttrSet("synology_iscsi_lun.test", "uuid"),
					resource.TestCheckResourceAttr("synology_iscsi_target.test", "chap_user", "tfaccuser"),
					resource.TestCheckResourceAttr("synology_iscsi_target.test", "lun_uuids.#", "1"),
					resource.TestCheckResourceAttrPair("synology_iscsi_target.test", "lun_uuids.0", "synology_iscsi_lun.test", "uuid"),
					resource.TestCheckResourceAttrSet("synology_iscsi_target.test", "target_id"),
					resource.TestCheckResourceAttrSet("data.synology_iscsi_luns.all", "luns.0.name"),
					resource.TestCheckResourceAttrSet("data.synology_iscsi_targets.all", "targets.0.name"),
					func(*terraform.State) error {
						l, found, err := dsmiscsi.FindLUN(context.Background(), c, lunName)
						if err != nil || !found || !l.IsMapped() {
							return fmt.Errorf("DSM's LUN = %+v, %v, %v; want it mapped", l, found, err)
						}

						return nil
					},
				),
			},
			{
				// Grow the LUN and send a new CHAP password.
				Config: config(2*gib, "[synology_iscsi_lun.test.uuid]", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_iscsi_lun.test", "size_bytes", fmt.Sprint(2*gib)),
					resource.TestCheckResourceAttr("synology_iscsi_target.test", "chap_password_wo_version", "2"),
				),
			},
			{
				ResourceName:            "synology_iscsi_lun.test",
				ImportState:             true,
				ImportStateId:           lunName,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				ResourceName:            "synology_iscsi_target.test",
				ImportState:             true,
				ImportStateId:           targetName,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"chap_password_wo_version"},
			},
			{
				// An imported LUN is protected, so this configuration imports
				// without changes.
				Config: acctest.LiveConfig(fmt.Sprintf(`
resource "synology_iscsi_lun" "test" {
  name        = %q
  location    = %q
  size_bytes  = %d
  description = "created by an acceptance test"
}
`, lunName, volume, 2*gib)),
				ResourceName:    "synology_iscsi_lun.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// An imported target has no password versions, so this
				// configuration imports without changes.
				Config: acctest.LiveConfig(fmt.Sprintf(`
resource "synology_iscsi_target" "test" {
  name      = %q
  iqn       = %q
  chap_user = "tfaccuser"
}
`, targetName, iqn)),
				ResourceName:    "synology_iscsi_target.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Unmap, then destroy deletes the target and the LUN.
				Config: config(2*gib, "[]", 2),
				Check:  resource.TestCheckResourceAttr("synology_iscsi_target.test", "lun_uuids.#", "0"),
			},
		},
	})
}

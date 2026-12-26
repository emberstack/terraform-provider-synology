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
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			acctest.CheckGone(c, acctest.ISCSITargets, targetName),
			acctest.CheckGone(c, acctest.ISCSILUNs, lunName),
		),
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
						if err != nil || !found || l.Mapped == nil || !*l.Mapped {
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

// TestAccISCSIMappedLUN replaces a LUN a target presents, then removes another
// together with its lun_uuids entry in one apply, and destroys the last one
// while it is mapped.
func TestAccISCSIMappedLUN(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ISCSILUNs)
	volume := acctest.ShareVolume(t, c)
	first, second, targetName := acctest.Prefix+token+"-a", acctest.Prefix+token+"-b", acctest.Prefix+token+"-t"

	lun := func(label, name string) string {
		return fmt.Sprintf(`
resource "synology_iscsi_lun" %q {
  name                = %q
  location            = %q
  size_bytes          = %d
  deletion_protection = false
}
`, label, name, volume, gib)
	}

	target := func(uuids string) string {
		return fmt.Sprintf(`
resource "synology_iscsi_target" "test" {
  name      = %q
  iqn       = "iqn.2000-01.com.example:%s"
  lun_uuids = [%s]
}
`, targetName, targetName, uuids)
	}

	both := acctest.LiveConfig(lun("a", first) + lun("b", second) + target("synology_iscsi_lun.a.uuid, synology_iscsi_lun.b.uuid"))
	before := ""

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			acctest.CheckGone(c, acctest.ISCSITargets, targetName),
			acctest.CheckGone(c, acctest.ISCSILUNs, first, second),
		),
		Steps: []resource.TestStep{
			{
				Config: both,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_iscsi_target.test", "lun_uuids.#", "2"),
					resource.TestCheckResourceAttrWith("synology_iscsi_lun.a", "uuid", func(uuid string) error {
						before = uuid
						return nil
					}),
				),
			},
			{
				Taint:  []string{"synology_iscsi_lun.a"},
				Config: both,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_iscsi_target.test", "lun_uuids.#", "2"),
					resource.TestCheckTypeSetElemAttrPair("synology_iscsi_target.test", "lun_uuids.*", "synology_iscsi_lun.a", "uuid"),
					resource.TestCheckResourceAttrWith("synology_iscsi_lun.a", "uuid", func(uuid string) error {
						if uuid == before {
							return fmt.Errorf("the LUN was not replaced")
						}

						return nil
					}),
				),
			},
			{
				Config: acctest.LiveConfig(lun("a", first) + target("synology_iscsi_lun.a.uuid")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_iscsi_target.test", "lun_uuids.#", "1"),
					resource.TestCheckResourceAttrPair("synology_iscsi_target.test", "lun_uuids.0", "synology_iscsi_lun.a", "uuid"),
					acctest.CheckGone(c, acctest.ISCSILUNs, second),
				),
			},
		},
	})
}

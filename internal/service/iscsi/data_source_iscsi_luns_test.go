package iscsi_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestISCSIDataSources(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	uuid := f.AddISCSILUN("vm-disk", "/volume1", "BLUN_THICK", 4*gib)
	f.AddISCSILUN("archive", "/volume1", "BLUN", gib)
	f.AddISCSITarget("vm-target", "iqn.2000-01.com.example:vm", uuid)
	f.SetISCSITargetSessions("vm-target", 2)
	// DSM keeps the users of a mode that is turned off or down.
	f.SetISCSITargetAuth("vm-target", 0, "stale", "stale")
	f.AddISCSITarget("chap-target", "iqn.2000-01.com.example:chap")
	f.SetISCSITargetAuth("chap-target", 1, "initiator", "stale")
	f.AddISCSITarget("mutual-target", "iqn.2000-01.com.example:mutual")
	f.SetISCSITargetAuth("mutual-target", 2, "initiator", "target")

	const luns, targets = "data.synology_iscsi_luns.all", "data.synology_iscsi_targets.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
data "synology_iscsi_luns" "all" {}
data "synology_iscsi_targets" "all" {}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(luns, "luns.#", "2"),
				resource.TestCheckResourceAttr(luns, "luns.0.name", "archive"),
				resource.TestCheckResourceAttr(luns, "luns.0.type", "BLUN"),
				resource.TestCheckResourceAttr(luns, "luns.0.mapped", "false"),
				resource.TestCheckResourceAttr(luns, "luns.1.name", "vm-disk"),
				resource.TestCheckResourceAttr(luns, "luns.1.uuid", uuid),
				resource.TestCheckResourceAttr(luns, "luns.1.location", "/volume1"),
				resource.TestCheckResourceAttr(luns, "luns.1.type", "BLUN_THICK"),
				resource.TestCheckResourceAttr(luns, "luns.1.status", "normal"),
				resource.TestCheckResourceAttr(luns, "luns.1.size_bytes", "4294967296"),
				resource.TestCheckResourceAttr(luns, "luns.1.mapped", "true"),
				resource.TestCheckResourceAttr(targets, "targets.#", "3"),
				resource.TestCheckResourceAttr(targets, "targets.0.name", "chap-target"),
				resource.TestCheckResourceAttr(targets, "targets.0.authentication", "chap"),
				resource.TestCheckResourceAttr(targets, "targets.0.chap_user", "initiator"),
				resource.TestCheckNoResourceAttr(targets, "targets.0.mutual_chap_user"),
				resource.TestCheckResourceAttr(targets, "targets.0.lun_uuids.#", "0"),
				resource.TestCheckResourceAttr(targets, "targets.0.connected_sessions", "0"),
				resource.TestCheckResourceAttr(targets, "targets.1.name", "mutual-target"),
				resource.TestCheckResourceAttr(targets, "targets.1.authentication", "mutual_chap"),
				resource.TestCheckResourceAttr(targets, "targets.1.chap_user", "initiator"),
				resource.TestCheckResourceAttr(targets, "targets.1.mutual_chap_user", "target"),
				resource.TestCheckResourceAttr(targets, "targets.2.name", "vm-target"),
				resource.TestCheckResourceAttr(targets, "targets.2.target_id", "1"),
				resource.TestCheckResourceAttr(targets, "targets.2.iqn", "iqn.2000-01.com.example:vm"),
				resource.TestCheckResourceAttr(targets, "targets.2.authentication", "none"),
				resource.TestCheckNoResourceAttr(targets, "targets.2.chap_user"),
				resource.TestCheckNoResourceAttr(targets, "targets.2.mutual_chap_user"),
				resource.TestCheckResourceAttr(targets, "targets.2.enabled", "true"),
				resource.TestCheckResourceAttr(targets, "targets.2.status", "online"),
				resource.TestCheckResourceAttr(targets, "targets.2.lun_uuids.#", "1"),
				resource.TestCheckResourceAttr(targets, "targets.2.lun_uuids.0", uuid),
				resource.TestCheckResourceAttr(targets, "targets.2.connected_sessions", "2"),
			),
		}},
	})
}

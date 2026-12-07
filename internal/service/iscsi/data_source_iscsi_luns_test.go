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
				resource.TestCheckResourceAttr(targets, "targets.#", "1"),
				resource.TestCheckResourceAttr(targets, "targets.0.name", "vm-target"),
				resource.TestCheckResourceAttr(targets, "targets.0.target_id", "1"),
				resource.TestCheckResourceAttr(targets, "targets.0.iqn", "iqn.2000-01.com.example:vm"),
				resource.TestCheckResourceAttr(targets, "targets.0.authentication", "none"),
				resource.TestCheckNoResourceAttr(targets, "targets.0.chap_user"),
				resource.TestCheckResourceAttr(targets, "targets.0.enabled", "true"),
				resource.TestCheckResourceAttr(targets, "targets.0.status", "online"),
				resource.TestCheckResourceAttr(targets, "targets.0.lun_uuids.#", "1"),
				resource.TestCheckResourceAttr(targets, "targets.0.lun_uuids.0", uuid),
				resource.TestCheckResourceAttr(targets, "targets.0.connected_sessions", "2"),
			),
		}},
	})
}

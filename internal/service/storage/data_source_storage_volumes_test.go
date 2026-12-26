package storage_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestStorageVolumesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddVolume("/volume2", "ext4", "/dev/md3")

	const all, one = "data.synology_storage_volumes.all", "data.synology_storage_volume.one"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
data "synology_storage_volumes" "all" {}

data "synology_storage_volume" "one" {
  path = "/volume1"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(all, "volumes.#", "2"),
					resource.TestCheckResourceAttr(all, "volumes.0.path", "/volume1"),
					resource.TestCheckResourceAttr(all, "volumes.0.fs_type", "btrfs"),
					resource.TestCheckResourceAttr(all, "volumes.1.path", "/volume2"),
					resource.TestCheckResourceAttr(all, "volumes.1.fs_type", "ext4"),
					resource.TestCheckResourceAttr(one, "path", "/volume1"),
					resource.TestCheckResourceAttr(one, "volume_id", "1"),
					resource.TestCheckResourceAttr(one, "display_name", "Volume 1"),
					resource.TestCheckResourceAttr(one, "status", "normal"),
					resource.TestCheckResourceAttr(one, "raid_type", "basic"),
					resource.TestCheckResourceAttr(one, "location", "internal"),
					resource.TestCheckResourceAttr(one, "size_bytes", "527761911808"),
					resource.TestCheckResourceAttr(one, "free_bytes", "527268446208"),
					resource.TestCheckResourceAttr(one, "encrypted", "false"),
					resource.TestCheckResourceAttr(one, "read_only", "false"),
					resource.TestCheckResourceAttr(one, "crashed", "false"),
					resource.TestCheckResourceAttr(one, "deduplicated", "false"),
				),
			},
			{
				Config:      acctest.FakeConfig(f, "data \"synology_storage_volume\" \"one\" {\n  path = \"/volume9\"\n}\n"),
				ExpectError: regexp.MustCompile(`No such volume`),
			},
		},
	})
}

func TestStoragePoolsAndDisksDataSources(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	const pools, disks = "data.synology_storage_pools.all", "data.synology_storage_disks.all"
	config := acctest.FakeConfig(f, "data \"synology_storage_pools\" \"all\" {}\ndata \"synology_storage_disks\" \"all\" {}\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				// A virtual DSM has neither.
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(pools, "pools.#", "0"),
					resource.TestCheckResourceAttr(disks, "disks.#", "0"),
				),
			},
			{
				// Items as DSM's UI code reads them: none was recorded.
				PreConfig: func() {
					f.AddPool(map[string]any{"id": "reuse_1", "desc": "main", "status": "normal", "device_type": "shr_without_disk_protect",
						"size": map[string]any{"total": "3998614552576", "used": "3998614552576"}})
					f.AddDisk(map[string]any{"id": "sata1", "name": "Drive 1", "device": "/dev/sata1", "model": "HAT5300", "vendor": "Synology",
						"firm": "1010", "diskType": "SATA", "status": "normal", "size_total": "4000787030016"})
				},
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(pools, "pools.#", "1"),
					resource.TestCheckResourceAttr(pools, "pools.0.id", "reuse_1"),
					resource.TestCheckResourceAttr(pools, "pools.0.description", "main"),
					resource.TestCheckResourceAttr(pools, "pools.0.status", "normal"),
					resource.TestCheckResourceAttr(pools, "pools.0.raid_type", "shr_without_disk_protect"),
					resource.TestCheckResourceAttr(pools, "pools.0.size_bytes", "3998614552576"),
					resource.TestCheckResourceAttr(pools, "pools.0.used_bytes", "3998614552576"),
					resource.TestCheckResourceAttr(disks, "disks.#", "1"),
					resource.TestCheckResourceAttr(disks, "disks.0.id", "sata1"),
					resource.TestCheckResourceAttr(disks, "disks.0.name", "Drive 1"),
					resource.TestCheckResourceAttr(disks, "disks.0.device", "/dev/sata1"),
					resource.TestCheckResourceAttr(disks, "disks.0.model", "HAT5300"),
					resource.TestCheckResourceAttr(disks, "disks.0.vendor", "Synology"),
					resource.TestCheckResourceAttr(disks, "disks.0.firmware", "1010"),
					resource.TestCheckResourceAttr(disks, "disks.0.type", "SATA"),
					resource.TestCheckResourceAttr(disks, "disks.0.status", "normal"),
					resource.TestCheckResourceAttr(disks, "disks.0.size_bytes", "4000787030016"),
				),
			},
		},
	})
}

func TestStorageDataSourceFailure(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce("SYNO.Core.Storage.Pool.list", 105)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, "data \"synology_storage_pools\" \"all\" {}\n"),
			ExpectError: regexp.MustCompile(`Reading DSM storage pools`),
		}},
	})
}

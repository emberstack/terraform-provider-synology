package share_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestShareSnapshotsDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}, {"name": "empty", "vol_path": "/volume1", "uuid": "c3d4"}}
	f.AddSnapshot("media", "GMT+01-2026.12.01-10.00.00", "before upgrade", true)
	f.AddSnapshot("media", "GMT+01-2026.12.05-10.00.00", "", false)
	// Taken in summer time: by name alone it would come first.
	f.AddSnapshot("media", "GMT+02-2026.10.01-10.00.00", "in summer", false)

	ds := "data.synology_share_snapshots.media"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
data "synology_share_snapshots" "media" {
  share = "media"
}

data "synology_share_snapshots" "empty" {
  share = "empty"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "browsing_enabled", "false"),
					resource.TestCheckResourceAttr(ds, "local_time_format", "true"),
					resource.TestCheckResourceAttr(ds, "snapshots.#", "3"),
					resource.TestCheckResourceAttr(ds, "snapshots.0.name", "GMT+01-2026.12.05-10.00.00"),
					resource.TestCheckResourceAttr(ds, "snapshots.1.description", "before upgrade"),
					resource.TestCheckResourceAttr(ds, "snapshots.1.locked", "true"),
					resource.TestCheckResourceAttr(ds, "snapshots.1.scheduled", "false"),
					resource.TestCheckResourceAttr(ds, "snapshots.2.description", "in summer"),
					resource.TestCheckResourceAttr("data.synology_share_snapshots.empty", "snapshots.#", "0"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
data "synology_share_snapshots" "none" {
  share = "nothere"
}
`),
				ExpectError: regexp.MustCompile(`no such shared[[:space:]]+folder`),
			},
		},
	})
}

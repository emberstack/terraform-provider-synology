package share_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestShareDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{
		{
			"name": "media", "vol_path": "/volume1", "desc": "Media", "uuid": "a1b2", "hidden": false, "enable_recycle_bin": true,
			"recycle_bin_admin_only": false, "hide_unreadable": true, "enable_share_cow": true, "enable_share_compress": true,
			"quota_value": 2048, "share_quota_used": 1.5, "share_quota_status": "v2", "encryption": 0, "is_aclmode": true,
			"worm_subvol_mode": "normal", "is_missing_share": false, "is_offline_share": false, "is_cold_storage_share": false,
			"is_share_moving": false,
		},
		// A row DSM lists as missing may lack its uuid: the data sources
		// report it instead of failing.
		{"name": "gone", "vol_path": "/volume2", "is_missing_share": true},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
data "synology_share" "media" {
  name = "media"
}

data "synology_shares" "all" {}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_share.media", "uuid", "a1b2"),
					resource.TestCheckResourceAttr("data.synology_share.media", "volume", "/volume1"),
					resource.TestCheckResourceAttr("data.synology_share.media", "hide_unreadable", "true"),
					resource.TestCheckResourceAttr("data.synology_share.media", "copy_on_write", "true"),
					resource.TestCheckResourceAttr("data.synology_share.media", "compression", "true"),
					resource.TestCheckResourceAttr("data.synology_share.media", "quota_mb", "2048"),
					resource.TestCheckResourceAttr("data.synology_share.media", "quota_used_mb", "1.5"),
					resource.TestCheckResourceAttr("data.synology_share.media", "quota_status", "v2"),
					resource.TestCheckResourceAttr("data.synology_share.media", "encrypted", "false"),
					resource.TestCheckResourceAttr("data.synology_share.media", "acl_mode", "true"),
					resource.TestCheckResourceAttr("data.synology_share.media", "worm_mode", "normal"),
					resource.TestCheckResourceAttr("data.synology_share.media", "missing", "false"),
					resource.TestCheckResourceAttr("data.synology_share.media", "moving", "false"),
					resource.TestCheckResourceAttr("data.synology_shares.all", "shares.#", "2"),
					resource.TestCheckResourceAttr("data.synology_shares.all", "shares.0.name", "gone"),
					resource.TestCheckResourceAttr("data.synology_shares.all", "shares.0.missing", "true"),
					resource.TestCheckNoResourceAttr("data.synology_shares.all", "shares.0.uuid"),
					resource.TestCheckResourceAttr("data.synology_shares.all", "shares.1.quota_mb", "2048"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
data "synology_share" "none" {
  name = "nothere"
}
`),
				ExpectError: regexp.MustCompile(`No such shared folder`),
			},
		},
	})
}

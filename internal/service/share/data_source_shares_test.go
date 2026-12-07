package share_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestSharesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{
		{"name": "media", "vol_path": "/volume1", "desc": "Media library", "uuid": "a1b2", "hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": "yes"},
		{"name": "backup", "vol_path": "/volume2", "uuid": "c3d4"},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_shares" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.#", "2"),
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.0.name", "backup"),
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.0.volume", "/volume2"),
				resource.TestCheckNoResourceAttr("data.synology_shares.all", "shares.0.description"),
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.1.name", "media"),
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.1.uuid", "a1b2"),
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.1.hidden", "false"),
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.1.recycle_bin", "true"),
				resource.TestCheckResourceAttr("data.synology_shares.all", "shares.1.recycle_bin_admin_only", "true"),
			),
		}},
	})
}

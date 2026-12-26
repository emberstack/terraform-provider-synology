package share_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccShareDataSources reads a tfacc- shared folder through every
// shared-folder data source.
func TestAccShareDataSources(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	name := acctest.Prefix + token

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: accSettingsConfig(name, volume, `  quota_mb = 512`) + `
data "synology_share" "test" {
  name = synology_share.test.name
}

data "synology_shares" "all" {
  depends_on = [synology_share.test]
}

data "synology_share_permissions" "test" {
  share = synology_share.test.name
}

data "synology_share_snapshots" "test" {
  share = synology_share.test.name
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrPair("data.synology_share.test", "uuid", "synology_share.test", "uuid"),
				resource.TestCheckResourceAttr("data.synology_share.test", "quota_mb", "512"),
				resource.TestCheckResourceAttr("data.synology_share.test", "copy_on_write", "true"),
				resource.TestCheckResourceAttr("data.synology_share.test", "acl_mode", "true"),
				resource.TestCheckResourceAttr("data.synology_share.test", "encrypted", "false"),
				resource.TestCheckResourceAttr("data.synology_share.test", "worm_mode", "normal"),
				resource.TestCheckResourceAttr("data.synology_share.test", "missing", "false"),
				resource.TestCheckResourceAttr("data.synology_share.test", "quota_status", "v2"),
				resource.TestCheckResourceAttrSet("data.synology_shares.all", "shares.#"),
				resource.TestCheckTypeSetElemNestedAttrs("data.synology_share_permissions.test", "groups.*",
					map[string]string{"name": "administrators", "access": "read_write", "custom": "false"}),
				resource.TestCheckResourceAttr("data.synology_share_snapshots.test", "snapshots.#", "0"),
				resource.TestCheckResourceAttrSet("data.synology_share_snapshots.test", "browsing_enabled"),
			),
		}},
	})
}

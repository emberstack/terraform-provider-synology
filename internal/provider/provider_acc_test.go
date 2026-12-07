package provider_test

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccDataSources reads every data source from the DSM the environment
// names. It changes nothing, so it needs only TF_ACC and the connection
// variables.
func TestAccDataSources(t *testing.T) {
	acctest.PreCheck(t)

	// The provider runs in this process, so the plugin's own sign-out at exit
	// never runs; sign out every session the Terraform commands opened.
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_api_info" "auth" {
  names = ["SYNO.API.Auth"]
}

data "synology_shares" "all" {}
data "synology_users" "all" {}
data "synology_groups" "all" {}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_api_info.auth", "apis.SYNO.API.Auth.path", "entry.cgi"),
				resource.TestCheckResourceAttrSet("data.synology_shares.all", "shares.#"),
				resource.TestCheckResourceAttrSet("data.synology_users.all", "users.0.name"),
				resource.TestCheckResourceAttrSet("data.synology_groups.all", "groups.0.name"),
				resource.TestCheckResourceAttrSet("data.synology_groups.all", "groups.0.gid"),
			),
		}},
	})
}

package ddns_test

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func TestAccDDNSDataSources(t *testing.T) {
	acctest.PreCheck(t)

	// The provider runs in this process; sign out the sessions it opened.
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_ddns_external_ip" "test" {}
data "synology_ddns_interfaces" "test" {}
`),
			// Values are the test DSM's addresses: checked for presence only.
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_ddns_external_ip.test", "addresses.0.type"),
				resource.TestCheckResourceAttrSet("data.synology_ddns_interfaces.test", "interfaces.0.name"),
			),
		}},
	})
}

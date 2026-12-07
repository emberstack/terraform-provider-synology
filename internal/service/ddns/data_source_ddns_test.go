package ddns_test

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestDDNSDataSources(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
data "synology_ddns_external_ip" "test" {}
data "synology_ddns_interfaces" "test" {}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_ddns_external_ip.test", "addresses.#", "1"),
				resource.TestCheckResourceAttr("data.synology_ddns_external_ip.test", "addresses.0.type", "WAN"),
				resource.TestCheckResourceAttr("data.synology_ddns_external_ip.test", "addresses.0.ipv4", "192.0.2.10"),
				// DSM's all-zero IPv6 means none.
				resource.TestCheckNoResourceAttr("data.synology_ddns_external_ip.test", "addresses.0.ipv6"),
				resource.TestCheckResourceAttr("data.synology_ddns_interfaces.test", "interfaces.0.name", "eth0"),
				resource.TestCheckResourceAttr("data.synology_ddns_interfaces.test", "interfaces.0.ipv4", "198.51.100.7"),
				resource.TestCheckResourceAttr("data.synology_ddns_interfaces.test", "interfaces.0.ipv6.#", "0"),
			),
		}},
	})
}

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

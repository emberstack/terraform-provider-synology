package security_test

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccSecurityDataSources reads every data source of the family and
// changes nothing.
func TestAccSecurityDataSources(t *testing.T) {
	acctest.PreCheck(t)
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_firewall" "fw" {}
data "synology_firewall_profiles" "all" {}
data "synology_firewall_profile" "default" {
  name = "default"
}
data "synology_firewall_adapters" "all" {}
data "synology_firewall_geoip_countries" "all" {}
data "synology_system_services" "all" {}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_firewall.fw", "enabled"),
				resource.TestCheckResourceAttrSet("data.synology_firewall.fw", "profile"),
				resource.TestCheckResourceAttrSet("data.synology_firewall.fw", "port_check_enabled"),
				resource.TestCheckTypeSetElemAttr("data.synology_firewall_profiles.all", "names.*", "default"),
				resource.TestCheckResourceAttrSet("data.synology_firewall_profile.default", "adapters.global.default_policy"),
				resource.TestCheckTypeSetElemAttr("data.synology_firewall_adapters.all", "names.*", "global"),
				resource.TestCheckResourceAttrSet("data.synology_firewall_geoip_countries.all", "codes.0"),
				resource.TestCheckResourceAttrSet("data.synology_system_services.all", "services.0.id"),
				resource.TestCheckResourceAttrSet("data.synology_system_services.all", "services.0.active"),
				resource.TestCheckResourceAttrSet("data.synology_system_services.all", "ports.0.destination_ports.0"),
			),
		}},
	})
}

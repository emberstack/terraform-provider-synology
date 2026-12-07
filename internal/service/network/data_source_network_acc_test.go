package network_test

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccNetworkDataSources reads the network data sources. It changes
// nothing, so it needs only TF_ACC and the connection variables.
func TestAccNetworkDataSources(t *testing.T) {
	acctest.PreCheck(t)
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_network_interfaces" "all" {}
data "synology_network_bonds" "all" {}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_network_interfaces.all", "open_vswitch_enabled"),
				resource.TestCheckResourceAttrSet("data.synology_network_interfaces.all", "interfaces.0.name"),
				resource.TestCheckResourceAttrSet("data.synology_network_interfaces.all", "interfaces.0.status"),
				resource.TestCheckResourceAttrSet("data.synology_network_bonds.all", "bonds.#"),
			),
		}},
	})
}

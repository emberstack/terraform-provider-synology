package network_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestNetworkInterfacesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetEthernet("eth0", map[string]any{"enable_vlan": true, "vlan_id": 20, "ipv6": []any{map[string]any{"addr": "2001:db8::10", "prefix_length": 64}}})
	f.SetOpenVSwitch(true)

	const ds = "data.synology_network_interfaces.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_network_interfaces" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds, "open_vswitch_enabled", "true"),
				resource.TestCheckResourceAttr(ds, "interfaces.#", "2"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.name", "eth0"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.type", "lan"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.status", "connected"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.ipv4", "192.0.2.10"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.netmask", "255.255.255.0"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.gateway", "192.0.2.1"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.dns", "192.0.2.1"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.dhcp", "true"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.mtu", "1500"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.speed", "0"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.vlan_id", "20"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.mac", "02-00-00-00-00-01"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.ipv6.#", "1"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.ipv6.0", "2001:db8::10/64"),
				// PPPoE is not an Ethernet port: no Ethernet details.
				resource.TestCheckResourceAttr(ds, "interfaces.1.name", "pppoe"),
				resource.TestCheckResourceAttr(ds, "interfaces.1.status", "disconnected"),
				resource.TestCheckNoResourceAttr(ds, "interfaces.1.mtu"),
				resource.TestCheckNoResourceAttr(ds, "interfaces.1.mac"),
				resource.TestCheckNoResourceAttr(ds, "interfaces.1.vlan_id"),
				resource.TestCheckNoResourceAttr(ds, "interfaces.1.ipv6.#"),
			),
		}},
	})
}

func TestNetworkInterfacesDataSourceFailure(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce("SYNO.Core.Network.Ethernet.list", 105)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `data "synology_network_interfaces" "all" {}`),
			ExpectError: regexp.MustCompile(`Reading DSM network interfaces`),
		}},
	})
}

func TestNetworkBondsDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	const ds = "data.synology_network_bonds.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `data "synology_network_bonds" "all" {}`),
				Check:  resource.TestCheckResourceAttr(ds, "bonds.#", "0"),
			},
			{
				// An assumed item: no bond was recorded.
				PreConfig: func() {
					f.AddBond(map[string]any{
						"ifname": "bond0", "status": "connected", "mode": 4, "ip": "192.0.2.20", "mask": "255.255.255.0", "use_dhcp": false,
						"slaves": []any{map[string]any{"ifname": "eth1"}, map[string]any{"ifname": "eth0"}},
					})
				},
				Config: acctest.FakeConfig(f, `data "synology_network_bonds" "all" {}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "bonds.#", "1"),
					resource.TestCheckResourceAttr(ds, "bonds.0.name", "bond0"),
					resource.TestCheckResourceAttr(ds, "bonds.0.status", "connected"),
					resource.TestCheckResourceAttr(ds, "bonds.0.mode", "4"),
					resource.TestCheckResourceAttr(ds, "bonds.0.ipv4", "192.0.2.20"),
					resource.TestCheckResourceAttr(ds, "bonds.0.dhcp", "false"),
					resource.TestCheckResourceAttr(ds, "bonds.0.members.#", "2"),
					resource.TestCheckResourceAttr(ds, "bonds.0.members.0", "eth0"),
					resource.TestCheckResourceAttr(ds, "bonds.0.members.1", "eth1"),
				),
			},
			{
				// The bond is an interface too.
				Config: acctest.FakeConfig(f, `data "synology_network_interfaces" "all" {}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_network_interfaces.all", "interfaces.#", "3"),
					resource.TestCheckResourceAttr("data.synology_network_interfaces.all", "interfaces.0.name", "bond0"),
				),
			},
		},
	})
}

// With Open vSwitch on, the interface list names the bridge ovs_eth0 while
// the Ethernet list and the network summary keep eth0: the details are
// joined across the prefix.
func TestNetworkInterfacesDataSourceOpenVSwitchNames(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetOpenVSwitch(true)
	f.RenameInterface("eth0", "ovs_eth0")

	const ds = "data.synology_network_interfaces.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_network_interfaces" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds, "interfaces.0.name", "ovs_eth0"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.gateway", "192.0.2.1"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.dns", "192.0.2.1"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.mtu", "1500"),
				resource.TestCheckResourceAttr(ds, "interfaces.0.mac", "02-00-00-00-00-01"),
			),
		}},
	})
}

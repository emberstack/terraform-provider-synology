package security_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestFirewallDataSources(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetSecuritySetting("SYNO.Core.Security.Firewall", "enable_firewall", true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
data "synology_firewall" "fw" {}
data "synology_firewall_profiles" "all" {}
data "synology_firewall_adapters" "all" {}
data "synology_firewall_geoip_countries" "all" {}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_firewall.fw", "enabled", "true"),
				resource.TestCheckResourceAttr("data.synology_firewall.fw", "profile", "default"),
				resource.TestCheckResourceAttr("data.synology_firewall.fw", "port_check_enabled", "true"),
				resource.TestCheckResourceAttr("data.synology_firewall_profiles.all", "names.#", "2"),
				resource.TestCheckResourceAttr("data.synology_firewall_profiles.all", "names.0", "custom"),
				resource.TestCheckResourceAttr("data.synology_firewall_profiles.all", "names.1", "default"),
				resource.TestCheckResourceAttr("data.synology_firewall_adapters.all", "names.#", "5"),
				resource.TestCheckResourceAttr("data.synology_firewall_adapters.all", "names.0", "eth0"),
				resource.TestCheckResourceAttr("data.synology_firewall_geoip_countries.all", "codes.#", "5"),
				resource.TestCheckResourceAttr("data.synology_firewall_geoip_countries.all", "codes.0", "DE"),
			),
		}},
	})
}

func TestFirewallProfileDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFirewallProfile("office", map[string]any{
		"global": map[string]any{"policy": "deny", "rules": []any{
			map[string]any{
				"name": "ssh", "enable": true, "log": false, "policy": "allow", "port_group": "custom", "ports": "22",
				"port_direction": "destination", "protocol": "tcp", "source_ip_group": "netmask", "source_ip": "198.51.100.0/255.255.255.0",
			},
			map[string]any{
				"enable": false, "log": true, "policy": "deny", "port_group": "all", "protocol": "all",
				"source_ip_group": "geoip", "source_ip": []any{"RU", "KP"}, "unknown_key": 1,
			},
		}},
		"eth0": map[string]any{"policy": "none", "rules": []any{}},
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `data "synology_firewall_profile" "p" { name = "office" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.%", "2"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.global.default_policy", "deny"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.global.rules.#", "2"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.global.rules.0.name", "ssh"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.global.rules.0.ports", "22"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.global.rules.0.source", "198.51.100.0/255.255.255.0"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.global.rules.1.enabled", "false"),
					resource.TestCheckNoResourceAttr("data.synology_firewall_profile.p", "adapters.global.rules.1.name"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.global.rules.1.source", "RU,KP"),
					resource.TestCheckResourceAttr("data.synology_firewall_profile.p", "adapters.eth0.rules.#", "0"),
				),
			},
			{
				Config:      acctest.FakeConfig(f, `data "synology_firewall_profile" "p" { name = "missing" }`),
				ExpectError: regexp.MustCompile(`DSM\s+has\s+no\s+firewall\s+profile\s+"missing";\s+it\s+has\s+"custom",\s+"default",\s+"office"`),
			},
		},
	})
}

func TestSystemServicesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_system_services" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_system_services.all", "services.#", "3"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "services.0.id", "chronyd"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "services.0.enabled", "true"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "services.0.active", "true"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "services.2.id", "snmpd"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "services.2.status", "static"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "services.2.enabled", "false"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "ports.#", "3"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "ports.0.id", "cifs"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "ports.0.source_ports.#", "2"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "ports.1.id", "ftp"),
				resource.TestCheckResourceAttr("data.synology_system_services.all", "ports.1.destination_ports.1", "55536-55899"),
				resource.TestCheckNoResourceAttr("data.synology_system_services.all", "ports.1.source_ports"),
			),
		}},
	})
}

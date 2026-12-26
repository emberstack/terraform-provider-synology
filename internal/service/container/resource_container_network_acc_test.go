package container_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accApp is a shared folder with a running project of one container, the
// base of the network test.
func accApp(share, volume, more string) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  recycle_bin         = false
  deletion_protection = false
}

resource "synology_filestation_folder" "app" {
  path                = "/${synology_share.test.name}/app"
  deletion_protection = false
}

resource "synology_container_project" "app" {
  name    = "${synology_share.test.name}-app"
  path    = synology_filestation_folder.app.path
  content = "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n"
}
%s`, share, volume, more))
}

// dsmNetwork checks a network with the test's own client.
func dsmNetwork(c *client.Client, name, subnet string, members ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		n, found, err := dsmcontainer.FindNetwork(context.Background(), c, name)
		if err != nil || !found {
			return fmt.Errorf("network %s: found %v, %v", name, found, err)
		}

		if n.Subnet != subnet || n.Driver != "bridge" || !slices.Equal(n.Containers, members) && (len(members) > 0 || len(n.Containers) > 0) {
			return fmt.Errorf("network %s = subnet %s, driver %s, containers %v; want %s, bridge, %v", name, n.Subnet, n.Driver, n.Containers, subnet, members)
		}

		return nil
	}
}

// TestAccContainerNetwork creates networks in the documentation ranges,
// connects a project's container to one, replaces it with an IPv6 one, and
// imports.
func TestAccContainerNetwork(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ContainerProjects, acctest.ContainerNetworks, acctest.Shares)
	ctx := context.Background()

	share := acctest.Prefix + token + "-cn"
	netName, plainName := share+"-net", share+"-plain"
	app := share + "-app-app-1"
	volume := acctest.ShareVolume(t, c)

	network := func(subnet string) string {
		return fmt.Sprintf(`
resource "synology_container_network" "test" {
  name       = "${synology_share.test.name}-net"
  %s
  containers = ["${synology_container_project.app.name}-app-1"]
}
`, subnet)
	}

	plainWith := func(subnet, plain string) string {
		return network(subnet) + fmt.Sprintf(`
resource "synology_container_network" "plain" {
  name    = "${synology_share.test.name}-plain"
  subnet  = "198.51.100.0/25"
  gateway = "198.51.100.1"
%s
}

data "synology_container_networks" "all" {
  depends_on = [synology_container_network.test, synology_container_network.plain]
}
`, plain)
	}

	networks := func(subnet string) string { return plainWith(subnet, "") }

	v4 := "subnet = \"198.51.100.128/25\"\n  gateway = \"198.51.100.129\"\n  ip_range = \"198.51.100.192/26\""
	v6 := "subnet = \"203.0.113.0/24\"\n  gateway = \"203.0.113.1\"\n  enable_ipv6 = true\n  ipv6_subnet = \"2001:db8:1::/64\"\n  ipv6_gateway = \"2001:db8:1::1\""

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			for _, name := range []string{netName, plainName} {
				if _, found, err := dsmcontainer.FindNetwork(ctx, c, name); err != nil || found {
					return fmt.Errorf("network %s: found %v, %v", name, found, err)
				}
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: accApp(share, volume, networks(v4)),
				Check: resource.ComposeTestCheckFunc(
					dsmNetwork(c, netName, "198.51.100.128/25", app),
					dsmNetwork(c, plainName, "198.51.100.0/25"),
					resource.TestCheckResourceAttr("synology_container_network.test", "ip_range", "198.51.100.192/26"),
					resource.TestCheckResourceAttr("synology_container_network.test", "attached_containers.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_networks.all", "networks.*", map[string]string{
						"name": netName, "subnet": "198.51.100.128/25", "driver": "bridge", "containers.0": app,
					}),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_networks.all", "networks.*", map[string]string{"name": "bridge"}),
				),
			},
			{
				ResourceName: "synology_container_network.test", ImportState: true, ImportStateId: netName, ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "name", ImportStateVerifyIgnore: []string{"containers"},
			},
			{
				ResourceName: "synology_container_network.plain", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// A container connected outside Terraform blocks the destroy
				// of a network that does not manage it, and stays connected.
				PreConfig: func() {
					if err := dsmcontainer.SetNetworkContainers(ctx, c, plainName, []string{app}); err != nil {
						t.Fatal(err)
					}
				},
				Config:      accApp(share, volume, network(v4)),
				ExpectError: regexp.MustCompile(`(?s)1\s+connected\s+container\s+that\s+the\s+resource\s+does\s+not\s+manage:\s+` + regexp.QuoteMeta(app)),
			},
			{
				// containers = [] manages the list: the plan shows the
				// container leaving attached_containers, and the apply
				// disconnects it.
				PreConfig: func() {
					if err := dsmNetwork(c, plainName, "198.51.100.0/25", app)(nil); err != nil {
						t.Errorf("after the refused destroy: %v", err)
					}
				},
				Config: accApp(share, volume, plainWith(v4, "  containers = []")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_container_network.plain", plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue("synology_container_network.plain", tfjsonpath.New("attached_containers"), knownvalue.SetExact([]knownvalue.Check{})),
				}},
				Check: dsmNetwork(c, plainName, "198.51.100.0/25"),
			},
			{
				// Disconnected in DSM: the plan connects it again.
				PreConfig: func() {
					if err := dsmcontainer.SetNetworkContainers(ctx, c, netName, nil); err != nil {
						t.Fatal(err)
					}
				},
				Config: accApp(share, volume, networks(v4)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_container_network.test", plancheck.ResourceActionUpdate),
				}},
				Check: dsmNetwork(c, netName, "198.51.100.128/25", app),
			},
			{
				// A new subnet, with IPv6, replaces the network.
				Config: accApp(share, volume, networks(v6)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_container_network.test", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeTestCheckFunc(
					dsmNetwork(c, netName, "203.0.113.0/24", app),
					resource.TestCheckResourceAttr("synology_container_network.test", "ipv6_subnet", "2001:db8:1::/64"),
					resource.TestCheckResourceAttr("synology_container_network.test", "ipv6_gateway", "2001:db8:1::1"),
					resource.TestCheckNoResourceAttr("synology_container_network.test", "ip_range"),
				),
			},
		},
	})
}

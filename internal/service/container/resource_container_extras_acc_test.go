package container_test

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	dsmnetwork "github.com/emberstack/terraform-provider-synology/internal/dsm/network"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accApp is a shared folder with a running project of one container, the
// base of the network and action tests.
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

// TestAccContainerNetworkLockout plans, and never applies, a network whose
// subnet is the network of one of DSM's own interfaces, read at run time: the
// plan is refused. (The write guard would refuse the create too: such a
// subnet is outside the documentation ranges.)
func TestAccContainerNetworkLockout(t *testing.T) {
	acctest.PreCheck(t)

	c := acctest.Client(t)

	interfaces, err := dsmnetwork.Interfaces(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}

	var subnet netip.Prefix

	for _, it := range interfaces {
		if it.IPv4 == nil || it.Netmask == nil {
			continue
		}

		a, errA := netip.ParseAddr(*it.IPv4)
		m, errM := netip.ParseAddr(*it.Netmask)
		if errA != nil || errM != nil || !a.Is4() || a.IsLinkLocalUnicast() || a.IsUnspecified() {
			continue
		}

		ones, _ := net.IPMask(m.AsSlice()).Size()
		if ones > 0 && ones < 31 {
			subnet = netip.PrefixFrom(a, ones).Masked()
			break
		}
	}

	if !subnet.IsValid() {
		t.Skip("DSM lists no interface with an IPv4 network")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(fmt.Sprintf(`
resource "synology_container_network" "lockout" {
  name    = "%slockout"
  subnet  = %q
  gateway = %q
}
`, acctest.Prefix, subnet, subnet.Addr().Next())),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Subnet overlaps a network of DSM`),
		}},
	})
}

// TestAccContainerActions stops, starts, restarts and force-stops the
// container of a project the test builds with its own client, through
// actions triggered by a terraform_data resource. The project is not a
// resource here, so its own plan never starts the container again.
func TestAccContainerActions(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ContainerProjects, acctest.Shares)
	ctx := context.Background()

	share := acctest.Prefix + token + "-ca"
	project := share + "-app"
	app := project + "-app-1"

	if err := dsmshare.Create(ctx, c, share, dsmshare.Settings{Volume: acctest.ShareVolume(t, c)}); err != nil {
		t.Fatal(err)
	}

	if err := dsmfilestation.CreateFolder(ctx, c, "/"+share+"/app", false); err != nil {
		t.Fatal(err)
	}

	p, err := dsmcontainer.Create(ctx, c, project, "/"+share+"/app", appV1)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := dsmcontainer.Build(ctx, c, p.ID); err != nil {
		t.Fatal(err)
	}

	trigger := func(action, input, more string) string {
		return acctest.LiveConfig(fmt.Sprintf(`
action "synology_container_%[1]s" "this" {
  config {
    name = %[4]q
%[3]s
  }
}

resource "terraform_data" "trigger" {
  input = %[2]q

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.synology_container_%[1]s.this]
    }
  }
}
`, action, input, more, app))
	}

	var startedAt string

	state := func(running, newStart bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			x, found, err := dsmcontainer.FindContainer(ctx, c, app)
			if err != nil || !found {
				return fmt.Errorf("container %s: found %v, %v", app, found, err)
			}

			if x.Running != running {
				return fmt.Errorf("container %s running = %v, want %v", app, x.Running, running)
			}

			if newStart && x.StartedAt == startedAt {
				return fmt.Errorf("container %s did not start again (started %s)", app, x.StartedAt)
			}

			startedAt = x.StartedAt

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: trigger("stop", "1", ""), Check: state(false, false)},
			{Config: trigger("stop", "2", ""), Check: state(false, false)},
			{Config: trigger("start", "3", ""), Check: state(true, true)},
			{Config: trigger("restart", "4", ""), Check: state(true, true)},
			{Config: trigger("stop", "5", "    force = true"), Check: state(false, false)},
		},
	})
}

// TestAccContainerRegistry creates a registry entry for a registry that does
// not exist, changes it, sends a new password, and imports it, without
// touching Docker Hub's entry or the active registry.
func TestAccContainerRegistry(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ContainerRegistries)
	ctx := context.Background()

	name := acctest.Prefix + token + "-reg"

	before, err := dsmcontainer.Registries(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	hub, _ := before.Find("Docker Hub")

	untouched := func(*terraform.State) error {
		l, err := dsmcontainer.Registries(ctx, c)
		if err != nil {
			return err
		}

		if now, _ := l.Find("Docker Hub"); l.Using != before.Using || now != hub {
			return fmt.Errorf("Docker Hub entry %+v, active %s; want %+v, %s", now, l.Using, hub, before.Using)
		}

		return nil
	}

	config := func(url string, trust bool, version int) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_container_registry" "test" {
  name                = %q
  url                 = %q
  username            = "tfacc-user"
  password_wo         = "tfacc-password-%d"
  password_wo_version = %d
  trust_self_signed   = %t
}

data "synology_container_registries" "all" {
  depends_on = [synology_container_registry.test]
}
`, name, url, version, version, trust))
	}

	dsmRegistry := func(url string, trust bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			l, err := dsmcontainer.Registries(ctx, c)
			r, found := l.Find(name)

			if err != nil || !found || r.URL != url || deref(r.Username) != "tfacc-user" || r.TrustSelfSigned != trust {
				return fmt.Errorf("registry %s = %+v, %v, %v", name, r, found, err)
			}

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: resource.ComposeTestCheckFunc(untouched, func(*terraform.State) error {
			l, err := dsmcontainer.Registries(ctx, c)
			if _, found := l.Find(name); err != nil || found {
				return fmt.Errorf("registry %s: found %v, %v", name, found, err)
			}

			return nil
		}),
		Steps: []resource.TestStep{
			{
				Config: config("https://registry.example.com", false, 1),
				Check: resource.ComposeTestCheckFunc(
					dsmRegistry("https://registry.example.com", false), untouched,
					resource.TestCheckResourceAttr("data.synology_container_registries.all", "active", before.Using),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_registries.all", "registries.*", map[string]string{
						"name": name, "username": "tfacc-user", "builtin": "false", "active": "false",
					}),
				),
			},
			{
				ResourceName: "synology_container_registry.test", ImportState: true, ImportStateId: name, ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "name", ImportStateVerifyIgnore: []string{"password_wo_version"},
			},
			{Config: config("https://registry.example.com", true, 1), Check: resource.ComposeTestCheckFunc(dsmRegistry("https://registry.example.com", true), untouched)},
			{Config: config("https://registry2.example.com", true, 1), Check: resource.ComposeTestCheckFunc(dsmRegistry("https://registry2.example.com", true), untouched)},
			{Config: config("https://registry2.example.com", true, 2), Check: resource.ComposeTestCheckFunc(dsmRegistry("https://registry2.example.com", true), untouched)},
		},
	})
}

// TestAccContainerImage pulls an allow-listed image no other test uses,
// imports it, pulls it again, and deletes it.
func TestAccContainerImage(t *testing.T) {
	const repo, tag = "busybox", "1.36.1"

	acctest.ImageCleanup(t, repo, tag)
	c, _ := acctest.Setup(t)
	ctx := context.Background()

	config := func(trigger string) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_container_image" "test" {
  repository          = %q
  tag                 = %q
  pull_triggers       = { n = %q }
  deletion_protection = false
}

data "synology_container_images" "all" {
  depends_on = [synology_container_image.test]
}
`, repo, tag, trigger))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			if _, found, err := dsmcontainer.FindImage(ctx, c, repo, tag); err != nil || found {
				return fmt.Errorf("image %s:%s: found %v, %v", repo, tag, found, err)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config("1"),
				Check: resource.ComposeTestCheckFunc(
					func(s *terraform.State) error {
						img, found, err := dsmcontainer.FindImage(ctx, c, repo, tag)
						if err != nil || !found {
							return fmt.Errorf("image %s:%s: found %v, %v", repo, tag, found, err)
						}

						return resource.TestCheckResourceAttr("synology_container_image.test", "image_id", img.ID)(s)
					},
					resource.TestCheckResourceAttrSet("synology_container_image.test", "digest"),
					resource.TestCheckResourceAttrSet("synology_container_image.test", "size"),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_images.all", "images.*", map[string]string{
						"repository": repo, "tags.0": tag,
					}),
				),
			},
			{
				ResourceName: "synology_container_image.test", ImportState: true, ImportStateId: repo + ":" + tag, ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "repository", ImportStateVerifyIgnore: []string{"pull_triggers", "deletion_protection", "timeouts"},
			},
			{
				Config: config("2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_container_image.test", plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

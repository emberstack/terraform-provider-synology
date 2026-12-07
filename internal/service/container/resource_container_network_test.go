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

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	netAddr = "synology_container_network.test"
	netName = "tfacc-net"
)

func networkConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_container_network\" \"test\" {\n  name = \""+netName+"\"\n"+body+"\n}\n")
}

const docSubnet = `
  subnet   = "198.51.100.0/24"
  gateway  = "198.51.100.1"
  ip_range = "198.51.100.128/25"
`

func networkIs(f *dsmfake.Fake, subnet string, members ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		n, ok := f.DockerNetwork(netName)
		if !ok {
			return fmt.Errorf("no network %s", netName)
		}

		if n.Subnet != subnet {
			return fmt.Errorf("network subnet = %s, want %s", n.Subnet, subnet)
		}

		if len(members) == 0 && len(n.Members) == 0 {
			return nil
		}

		if !slices.Equal(n.Members, members) {
			return fmt.Errorf("network members = %v, want %v", n.Members, members)
		}

		return nil
	}
}

func networkGone(f *dsmfake.Fake) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if _, ok := f.DockerNetwork(netName); ok {
			return fmt.Errorf("network %s still exists", netName)
		}

		return nil
	}
}

func dockerCalls(f *dsmfake.Fake, apiMethod string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.Calls(apiMethod); n != want {
			return fmt.Errorf("%s sent %d times, want %d", apiMethod, n, want)
		}

		return nil
	}
}

func TestContainerNetworkLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-c1", "alpine:3.20", true, false)
	f.AddDockerContainer("tfacc-c2", "alpine:3.20", true, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             networkGone(f),
		Steps: []resource.TestStep{
			{
				Config: networkConfig(f, docSubnet),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(netAddr, "id", regexp.MustCompile(`^[0-9a-f]{64}$`)),
					resource.TestCheckResourceAttr(netAddr, "subnet", "198.51.100.0/24"),
					resource.TestCheckResourceAttr(netAddr, "gateway", "198.51.100.1"),
					resource.TestCheckResourceAttr(netAddr, "ip_range", "198.51.100.128/25"),
					resource.TestCheckResourceAttr(netAddr, "driver", "bridge"),
					resource.TestCheckResourceAttr(netAddr, "enable_ipv6", "false"),
					resource.TestCheckResourceAttr(netAddr, "attached_containers.#", "0"),
					resource.TestCheckNoResourceAttr(netAddr, "containers"),
					networkIs(f, "198.51.100.0/24"),
					dockerCalls(f, "SYNO.Docker.Network.set", 0),
				),
			},
			{ResourceName: netAddr, ImportState: true, ImportStateId: netName, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"},
			{ResourceName: netAddr, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				// Membership is managed once containers is set.
				Config: networkConfig(f, docSubnet+`  containers = ["tfacc-c1", "tfacc-c2"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					networkIs(f, "198.51.100.0/24", "tfacc-c1", "tfacc-c2"),
					resource.TestCheckResourceAttr(netAddr, "attached_containers.#", "2"),
				),
			},
			{
				// A container connected outside Terraform shows as a change,
				// and is disconnected.
				PreConfig: func() {
					f.AddDockerContainer("tfacc-c3", "alpine:3.20", true, false)
					f.ConnectDockerNetwork(netName, "tfacc-c3")
				},
				Config: networkConfig(f, docSubnet+`  containers = ["tfacc-c1"]`),
				Check:  networkIs(f, "198.51.100.0/24", "tfacc-c1"),
			},
			{
				// A new subnet replaces the network; destroy disconnects the
				// managed container first.
				Config: networkConfig(f, `
  subnet     = "203.0.113.0/24"
  gateway    = "203.0.113.1"
  containers = ["tfacc-c1"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					networkIs(f, "203.0.113.0/24", "tfacc-c1"),
					resource.TestCheckNoResourceAttr(netAddr, "ip_range"),
				),
			},
		},
	})
}

func TestContainerNetworkAutoSubnetAndIPv6(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				// Docker picks a subnet; it shows after create and stays.
				Config: networkConfig(f, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(netAddr, "subnet", regexp.MustCompile(`^192\.168\.\d+\.0/20$`)),
					resource.TestMatchResourceAttr(netAddr, "gateway", regexp.MustCompile(`^192\.168\.\d+\.1$`)),
				),
			},
			{
				Config: networkConfig(f, `
  subnet        = "203.0.113.0/24"
  gateway       = "203.0.113.1"
  enable_ipv6   = true
  ipv6_subnet   = "2001:db8:1::/64"
  ipv6_gateway  = "2001:db8:1::1"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(netAddr, "enable_ipv6", "true"),
					resource.TestCheckResourceAttr(netAddr, "ipv6_subnet", "2001:db8:1::/64"),
					resource.TestCheckResourceAttr(netAddr, "ipv6_gateway", "2001:db8:1::1"),
					resource.TestCheckNoResourceAttr(netAddr, "ipv6_ip_range"),
				),
			},
			{ResourceName: netAddr, ImportState: true, ImportStateId: netName, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"},
		},
	})
}

func TestContainerNetworkNeverAdopts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerNetwork(netName, "203.0.113.0/24", "203.0.113.1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet), ExpectError: regexp.MustCompile(`(?s)already has a network named "tfacc-net".*import`)},
			{
				// Created by someone else between the read and the create.
				PreConfig: func() {
					f.RemoveDockerNetwork(netName)
					f.FailOnce("SYNO.Docker.Network.create", 1800)
				},
				Config:      networkConfig(f, docSubnet),
				ExpectError: regexp.MustCompile(`appeared in DSM while this one was being created`),
			},
			{
				PreConfig:   func() { f.AddDockerNetwork("tfacc-other", "198.51.100.0/24", "198.51.100.1") },
				Config:      networkConfig(f, docSubnet),
				ExpectError: regexp.MustCompile(`overlaps the subnet of another Docker network`),
			},
		},
	})
}

func TestContainerNetworkLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce("SYNO.Docker.Network.create", 117)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet), ExpectError: regexp.MustCompile(`created, but the reply was lost`)},
			{
				// Saved as tainted: the next apply replaces it.
				Config: networkConfig(f, docSubnet),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: networkIs(f, "198.51.100.0/24"),
			},
		},
	})
}

func TestContainerNetworkOutsideChanges(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-c1", "alpine:3.20", true, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet)},
			{
				// Deleted outside Terraform: created again.
				PreConfig: func() { f.RemoveDockerNetwork(netName) },
				Config:    networkConfig(f, docSubnet),
				Check:     networkIs(f, "198.51.100.0/24"),
			},
			{
				// A container the resource does not manage blocks destroy.
				PreConfig:   func() { f.ConnectDockerNetwork(netName, "tfacc-c1") },
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`(?s)1\s+connected\s+container\s+that\s+the\s+resource\s+does\s+not\s+manage.*tfacc-c1`),
			},
			{
				// Listing it in containers lets destroy disconnect it.
				Config: networkConfig(f, docSubnet+`  containers = ["tfacc-c1"]`),
			},
			{
				Config: acctest.FakeConfig(f, ""),
				Check:  networkGone(f),
			},
			{Config: networkConfig(f, docSubnet)},
			{
				PreConfig:   func() { f.ReplaceDockerNetwork(netName) },
				Config:      networkConfig(f, docSubnet),
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// Forget it, so the test's destroy leaves it.
				Config: acctest.FakeConfig(f, `
removed {
  from = synology_container_network.test
  lifecycle {
    destroy = false
  }
}
`),
			},
		},
	})
}

// With containers set, a container connected outside Terraform, such as by a
// compose project that uses the network as external, is never counted as
// managed: destroy is refused while it is connected, naming how many, and it
// is disconnected only by an update whose plan shows it leaving
// attached_containers.
func TestContainerNetworkDestroyKeepsOutsideContainer(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-outside", "alpine:3.20", true, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             networkGone(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet+`  containers = []`)},
			{
				PreConfig:   func() { f.ConnectDockerNetwork(netName, "tfacc-outside") },
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`(?s)1\s+connected\s+container\s+that\s+the\s+resource\s+does\s+not\s+manage.*tfacc-outside`),
			},
			{
				// Still connected, and not managed: the plan shows it leaving.
				PreConfig: func() {
					if err := networkIs(f, "198.51.100.0/24", "tfacc-outside")(nil); err != nil {
						t.Errorf("after the refused destroy: %v", err)
					}
				},
				Config: networkConfig(f, docSubnet+`  containers = []`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(netAddr, tfjsonpath.New("containers"), knownvalue.SetExact([]knownvalue.Check{})),
					plancheck.ExpectKnownValue(netAddr, tfjsonpath.New("attached_containers"), knownvalue.SetExact([]knownvalue.Check{})),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					networkIs(f, "198.51.100.0/24"),
					resource.TestCheckResourceAttr(netAddr, "containers.#", "0"),
					resource.TestCheckResourceAttr(netAddr, "attached_containers.#", "0"),
				),
			},
		},
	})
}

// A replacement deletes the network first, so it is refused too while a
// container the resource does not manage is connected; the managed one stays
// connected. Once the other is gone, the replacement connects the managed
// one to the new network.
func TestContainerNetworkReplaceKeepsOutsideContainer(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-managed", "alpine:3.20", true, false)
	f.AddDockerContainer("tfacc-compose-app-1", "alpine:3.20", true, false)

	newSubnet := `
  subnet     = "203.0.113.0/24"
  gateway    = "203.0.113.1"
  containers = ["tfacc-managed"]
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet+`  containers = ["tfacc-managed"]`)},
			{
				PreConfig: func() { f.ConnectDockerNetwork(netName, "tfacc-compose-app-1") },
				Config:    networkConfig(f, newSubnet),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				ExpectError: regexp.MustCompile(`(?s)does\s+not\s+manage:\s+tfacc-compose-app-1`),
			},
			{
				PreConfig: func() {
					if err := networkIs(f, "198.51.100.0/24", "tfacc-compose-app-1", "tfacc-managed")(nil); err != nil {
						t.Errorf("after the refused replacement: %v", err)
					}

					f.DisconnectDockerNetwork(netName, "tfacc-compose-app-1")
				},
				Config: networkConfig(f, newSubnet),
				Check:  networkIs(f, "203.0.113.0/24", "tfacc-managed"),
			},
		},
	})
}

// connectAfterPlan connects a container between the plan and the apply, as
// a compose project starting meanwhile would.
type connectAfterPlan struct {
	f                  *dsmfake.Fake
	network, container string
}

func (c connectAfterPlan) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	c.f.ConnectDockerNetwork(c.network, c.container)
}

// atApply runs fn between the plan and the apply, such as to queue a fake
// hook for the apply's calls only.
type atApply func()

func (fn atApply) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	fn()
}

// Destroy decides on the members DSM lists when it runs, not on those the
// plan read: a container connected after the plan is not managed, so the
// destroy is refused, naming it, and nothing is disconnected.
func TestContainerNetworkDestroyRefusesContainerConnectedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-managed", "alpine:3.20", true, false)
	f.AddDockerContainer("tfacc-late", "alpine:3.20", true, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             networkGone(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet+`  containers = ["tfacc-managed"]`)},
			{
				// The first network list after the plan is the read Delete
				// starts with.
				Config: acctest.FakeConfig(f, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionDestroy),
					atApply(func() {
						f.BeforeDockerCall("SYNO.Docker.Network.list", func() { f.ConnectDockerNetwork(netName, "tfacc-late") })
					}),
				}},
				ExpectError: regexp.MustCompile(`(?s)Containers are connected to the Docker network.*1\s+connected\s+container\s+that\s+the\s+resource\s+does\s+not\s+manage:\s+tfacc-late`),
			},
			{
				PreConfig: func() {
					if err := networkIs(f, "198.51.100.0/24", "tfacc-late", "tfacc-managed")(nil); err != nil {
						t.Errorf("after the refused destroy: %v", err)
					}

					f.DisconnectDockerNetwork(netName, "tfacc-late")
				},
				Config: acctest.FakeConfig(f, ""),
				Check:  networkGone(f),
			},
		},
	})
}

// The member list is authoritative, but only as the plan showed it: a
// container connected after the plan is not disconnected, and the apply is
// refused instead.
func TestContainerNetworkConnectedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-c1", "alpine:3.20", true, false)
	f.AddDockerContainer("tfacc-late", "alpine:3.20", true, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet)},
			{
				Config: networkConfig(f, docSubnet+`  containers = ["tfacc-c1"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					connectAfterPlan{f, netName, "tfacc-late"},
				}},
				ExpectError: regexp.MustCompile(`(?s)Containers were connected after the plan.*tfacc-late`),
			},
			{
				// The next plan shows it, and its apply disconnects it.
				PreConfig: func() {
					if err := networkIs(f, "198.51.100.0/24", "tfacc-late")(nil); err != nil {
						t.Errorf("after the refused update: %v", err)
					}
				},
				Config: networkConfig(f, docSubnet+`  containers = ["tfacc-c1"]`),
				Check:  networkIs(f, "198.51.100.0/24", "tfacc-c1"),
			},
		},
	})
}

// A subnet that overlaps the network of one of DSM's own interfaces (the
// fake's eth0 is 192.0.2.10/24) is refused at plan time, whether it holds
// DSM's address or only part of its network; one known only at apply is
// refused there, before the create is sent.
func TestContainerNetworkLockoutGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for _, body := range []string{
		"  subnet = \"192.0.2.0/24\"\n  gateway = \"192.0.2.1\"",
		"  subnet = \"192.0.0.0/16\"\n  gateway = \"192.0.0.1\"",
		"  subnet = \"192.0.2.128/25\"\n  gateway = \"192.0.2.129\"",
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      networkConfig(f, body),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Subnet overlaps a network of DSM.*192\.0\.2\.0/24.*eth0`),
			}},
		})
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "terraform_data" "subnet" {
  input = "192.0.2.0/24"
}

resource "synology_container_network" "test" {
  name    = "`+netName+`"
  subnet  = terraform_data.subnet.output
  gateway = "192.0.2.1"
}
`),
			ExpectError: regexp.MustCompile(`Subnet overlaps a network of DSM`),
		}},
	})

	if n := f.Calls("SYNO.Docker.Network.create"); n != 0 {
		t.Fatalf("create sent %d times", n)
	}

	// The documentation ranges the tests use are clear of it.
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps:                    []resource.TestStep{{Config: networkConfig(f, docSubnet), Check: networkIs(f, "198.51.100.0/24")}},
	})
}

// Create checks the subnet again just before it creates the network: an
// address DSM took after the plan, here an IPv6 address on eth0 that only the
// read before the create sees, is refused there.
func TestContainerNetworkLockoutAtCreate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: func() {
				f.BeforeDockerCall("SYNO.Docker.Network.list", func() {
					f.SetEthernet("eth0", map[string]any{"ipv6": []any{"2001:db8:1::10/64"}})
				})
			},
			Config: networkConfig(f, `
  subnet        = "203.0.113.0/24"
  gateway       = "203.0.113.1"
  enable_ipv6   = true
  ipv6_subnet   = "2001:db8:1::/64"
  ipv6_gateway  = "2001:db8:1::1"
`),
			ExpectError: regexp.MustCompile(`(?s)Subnet overlaps a network of DSM.*2001:db8:1::/64.*eth0`),
		}},
	})

	if n := f.Calls("SYNO.Docker.Network.create"); n != 0 {
		t.Fatalf("create sent %d times", n)
	}
}

func TestContainerNetworkMembershipFailure(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: networkConfig(f, docSubnet)},
			{
				Config:      networkConfig(f, docSubnet+`  containers = ["tfacc-none"]`),
				ExpectError: regexp.MustCompile(`DSM error 1801`),
			},
			{
				// State holds what DSM lists, so the change is planned again.
				Config:             networkConfig(f, docSubnet+`  containers = ["tfacc-none"]`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: networkConfig(f, docSubnet+`  containers = []`)},
		},
	})
}

// An update whose set fails keeps containers to what the plan or the prior
// state managed: a container connected outside Terraform, which the plan
// showed leaving, is not counted as managed, so destroy still refuses it.
func TestContainerNetworkFailedSetKeepsOutsideUnmanaged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-managed", "alpine:3.20", true, false)
	f.AddDockerContainer("tfacc-outside", "alpine:3.20", true, false)

	cfg := networkConfig(f, docSubnet+`  containers = ["tfacc-managed"]`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             networkGone(f),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					f.ConnectDockerNetwork(netName, "tfacc-outside")
					f.FailOnce("SYNO.Docker.Network.set", dsmcontainer.CodeNetworkMembership)
				},
				Config:      cfg,
				ExpectError: regexp.MustCompile(`Connecting containers to DSM Docker network`),
			},
			{
				PreConfig: func() {
					if err := networkIs(f, "198.51.100.0/24", "tfacc-managed", "tfacc-outside")(nil); err != nil {
						t.Errorf("after the failed update: %v", err)
					}
				},
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`(?s)1\s+connected\s+container\s+that\s+the\s+resource\s+does\s+not\s+manage.*tfacc-outside`),
			},
			{
				PreConfig: func() {
					if err := networkIs(f, "198.51.100.0/24", "tfacc-managed", "tfacc-outside")(nil); err != nil {
						t.Errorf("after the refused destroy: %v", err)
					}

					f.DisconnectDockerNetwork(netName, "tfacc-outside")
				},
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					networkIs(f, "198.51.100.0/24", "tfacc-managed"),
					resource.TestCheckResourceAttr(netAddr, "containers.#", "1"),
					resource.TestCheckResourceAttr(netAddr, "attached_containers.#", "1"),
				),
			},
		},
	})
}

// A container connected between the create and the set that connects the
// configured ones stays connected: the plan never showed it. It is not
// managed, so the next plan shows it leaving attached_containers and only
// that plan's apply disconnects it.
func TestContainerNetworkCreateKeepsContainerConnectedMeanwhile(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-managed", "alpine:3.20", true, false)
	f.AddDockerContainer("tfacc-outside", "alpine:3.20", true, false)

	cfg := networkConfig(f, docSubnet+`  containers = ["tfacc-managed"]`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             networkGone(f),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					// The first list is the check before the create, the
					// second the read after it.
					f.BeforeDockerCall("SYNO.Docker.Network.list", func() {})
					f.BeforeDockerCall("SYNO.Docker.Network.list", func() { f.ConnectDockerNetwork(netName, "tfacc-outside") })
				},
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					networkIs(f, "198.51.100.0/24", "tfacc-managed", "tfacc-outside"),
					resource.TestCheckResourceAttr(netAddr, "containers.#", "1"),
					resource.TestCheckTypeSetElemAttr(netAddr, "containers.*", "tfacc-managed"),
					resource.TestCheckResourceAttr(netAddr, "attached_containers.#", "2"),
				),
				ExpectNonEmptyPlan: true,
			},
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(netAddr, tfjsonpath.New("attached_containers"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("tfacc-managed")})),
				}},
				Check: networkIs(f, "198.51.100.0/24", "tfacc-managed"),
			},
		},
	})
}

func TestContainerNetworkValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for _, tc := range []struct{ body, want string }{
		{`  subnet = "198.51.100.0/24"`, `Set subnet and gateway together`},
		{`  gateway = "198.51.100.1"`, `Set subnet and gateway together`},
		{"  subnet = \"198.51.100.1/24\"\n  gateway = \"198.51.100.1\"", `no host bits set`},
		{"  subnet = \"198.51.100.0/24\"\n  gateway = \"203.0.113.1\"", `does not lie in`},
		{"  subnet = \"198.51.100.0/24\"\n  gateway = \"198.51.100.1\"\n  ip_range = \"198.51.0.0/16\"", `does not lie in`},
		{`  ip_range = "198.51.100.0/25"`, `ip_range needs a subnet`},
		{`  enable_ipv6 = true`, `IPv6 needs a subnet and gateway`},
		{`  ipv6_subnet = "2001:db8:1::/64"`, `IPv6 settings without IPv6`},
		{"  enable_ipv6 = true\n  ipv6_subnet = \"198.51.100.0/24\"\n  ipv6_gateway = \"2001:db8:1::1\"", `must be an IPv6 network`},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps:                    []resource.TestStep{{Config: networkConfig(f, tc.body), PlanOnly: true, ExpectError: regexp.MustCompile(tc.want)}},
		})
	}

	for _, name := range []string{"bridge", "-net", "a b"} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_container_network\" \"test\" {\n  name = %q\n}\n", name)),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid network name|Docker's own network`),
			}},
		})
	}

	// Docker's own networks are never imported.
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:        acctest.FakeConfig(f, "resource \"synology_container_network\" \"test\" {\n  name = \"tfacc-x\"\n}\n"),
			ResourceName:  netAddr,
			ImportState:   true,
			ImportStateId: "bridge",
			ExpectError:   regexp.MustCompile(`Docker's own network`),
		}},
	})
}

func TestContainerNetworksDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-c1", "alpine:3.20", true, false)
	f.AddDockerNetwork("tfacc-a", "198.51.100.0/24", "198.51.100.1", "tfacc-c1")

	const ds = "data.synology_container_networks.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_container_networks" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds, "networks.#", "3"),
				resource.TestCheckResourceAttr(ds, "networks.0.name", "bridge"),
				resource.TestCheckResourceAttr(ds, "networks.0.subnet", "172.17.0.0/16"),
				resource.TestCheckResourceAttr(ds, "networks.1.name", "host"),
				resource.TestCheckNoResourceAttr(ds, "networks.1.subnet"),
				resource.TestCheckResourceAttr(ds, "networks.1.driver", "host"),
				resource.TestCheckResourceAttr(ds, "networks.2.name", "tfacc-a"),
				resource.TestCheckResourceAttr(ds, "networks.2.containers.0", "tfacc-c1"),
				resource.TestCheckResourceAttr(ds, "networks.2.enable_ipv6", "false"),
				resource.TestCheckNoResourceAttr(ds, "networks.2.ipv6_subnet"),
			),
		}},
	})
}

func TestContainerNetworkNotShown(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-c1", "alpine:3.20", true, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				// DSM acknowledges the create but never applies it.
				PreConfig:   func() { f.IgnoreOnce("SYNO.Docker.Network.create") },
				Config:      networkConfig(f, docSubnet),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{
				// A container that cannot be connected on create: saved as
				// tainted.
				Config:      networkConfig(f, docSubnet+`  containers = ["tfacc-none"]`),
				ExpectError: regexp.MustCompile(`(?s)DSM error 1801.*saved as tainted`),
			},
			{
				Config: networkConfig(f, docSubnet),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(netAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
			{
				// DSM acknowledges the membership change but never applies it.
				PreConfig:   func() { f.IgnoreOnce("SYNO.Docker.Network.set") },
				Config:      networkConfig(f, docSubnet+`  containers = ["tfacc-c1"]`),
				ExpectError: regexp.MustCompile(`does not list exactly the configured containers`),
			},
			{Config: networkConfig(f, docSubnet+`  containers = ["tfacc-c1"]`), Check: networkIs(f, "198.51.100.0/24", "tfacc-c1")},
		},
	})
}

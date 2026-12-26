package security_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const dosAPI = "SYNO.Core.Security.DoS"

func dosOn(f *dsmfake.Fake, adapter string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.DoSProtection(adapter); got != want {
			return fmt.Errorf("DSM DoS protection on %s = %v, want %v", adapter, got, want)
		}

		return nil
	}
}

func TestSecurityDoSProtectionLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dosOn(f, "pppoe", true),
		Steps: []resource.TestStep{
			{
				Config: config(f, "synology_security_dos_protection", "  adapters = { pppoe = true }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_dos_protection.test", "id", "dos_protection"),
					resource.TestCheckResourceAttr("synology_security_dos_protection.test", "adapters.%", "1"),
					resource.TestCheckResourceAttr("synology_security_dos_protection.test", "adapters.pppoe", "true"),
					dosOn(f, "pppoe", true),
					dosOn(f, "eth0", false),
					calls(f, dosAPI+".set", 1),
				),
			},
			{
				// An interface left out is not managed.
				PreConfig: func() { f.SetDoSProtection("eth0", true) },
				Config:    config(f, "synology_security_dos_protection", "  adapters = { pppoe = true }\n"),
				PlanOnly:  true,
			},
			{
				// Imported, every interface shows.
				ResourceName:            "synology_security_dos_protection.test",
				ImportState:             true,
				ImportStateId:           "dos_protection",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"adapters"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["adapters.%"]; got != "2" {
						return fmt.Errorf("an import shows %s interfaces, want 2", got)
					}

					return nil
				},
			},
			{
				ResourceName:    "synology_security_dos_protection.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				Config:          config(f, "synology_security_dos_protection", ""),
			},
		},
	})
}

// The write carries every interface, as the Control Panel's does.
func TestSecurityDoSProtectionWritesEveryInterface(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "synology_security_dos_protection", "  adapters = { eth0 = true }\n"),
			Check:  resource.ComposeAggregateTestCheckFunc(dosOn(f, "eth0", true), dosOn(f, "pppoe", false)),
		}},
	})
}

func TestSecurityDoSProtectionRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      config(f, "synology_security_dos_protection", "  adapters = { wlan9 = true }\n"),
				ExpectError: regexp.MustCompile(`DSM\s+has\s+no\s+network\s+interface\s+"wlan9";\s+it\s+has\s+"eth0",\s+"pppoe"`),
			},
			{
				Config:      config(f, "synology_security_dos_protection", "  adapters = { eth0 = null }\n"),
				ExpectError: regexp.MustCompile(`"eth0"\s+is\s+null`),
			},
		},
	})

	if n := f.Calls(dosAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; refusals write nothing", n)
	}
}

// An empty map manages no interface: state shows none, also after a refresh,
// and nothing is written.
func TestSecurityDoSProtectionEmptyMap(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	empty := config(f, "synology_security_dos_protection", "  adapters = {}\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: empty,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_dos_protection.test", "adapters.%", "0"), calls(f, dosAPI+".set", 0)),
			},
			{Config: empty, PlanOnly: true},
		},
	})
}

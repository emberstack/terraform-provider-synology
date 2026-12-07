package terminal_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const api = "SYNO.Core.Terminal"

func terminalConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "resource \"synology_terminal\" \"test\" {\n"+body+"}\n")
}

func dsmHas(f *dsmfake.Fake, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.SecuritySetting(api, key); fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func inUse(f *dsmfake.Fake, list string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.TerminalAlgorithmsInUse(list); !slices.Equal(got, want) {
			return fmt.Errorf("DSM %s in use = %v, want %v", list, got, want)
		}

		return nil
	}
}

func sent(f *dsmfake.Fake, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := fmt.Sprint(f.LastKeys(api + ".set")); got != want {
			return fmt.Errorf("the last set sent %s, want %s", got, want)
		}

		return nil
	}
}

func sets(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(api + ".set"); got != want {
			return fmt.Errorf("%d set calls, want %d", got, want)
		}

		return nil
	}
}

const reduced = `  ssh_enabled = true
  ssh_ciphers = ["aes256-gcm@openssh.com", "chacha20-poly1305@openssh.com"]
`

func TestTerminalLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dsmHas(f, "enable_ssh", true),
		Steps: []resource.TestStep{
			{
				Config: terminalConfig(f, reduced),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "id", "terminal"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_enabled", "true"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_port", "22"),
					resource.TestCheckResourceAttr("synology_terminal.test", "telnet_enabled", "false"),
					resource.TestCheckResourceAttr("synology_terminal.test", "console_forbidden", "false"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_ciphers.#", "2"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_kex_algorithms.#", "3"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_macs.#", "3"),
					dsmHas(f, "enable_ssh", true),
					inUse(f, "ssh_cipher", "aes256-gcm@openssh.com", "chacha20-poly1305@openssh.com"),
					inUse(f, "ssh_kex", "curve25519-sha256", "diffie-hellman-group14-sha256", "ecdh-sha2-nistp256"),
					sent(f, "[enable_ssh ssh_cipher]"),
				),
			},
			{
				// Lists DSM changes outside Terraform that the configuration
				// leaves unset plan nothing.
				PreConfig: func() { f.SetSecuritySetting(api, "forbid_console", true) },
				Config:    terminalConfig(f, reduced),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr("synology_terminal.test", "console_forbidden", "true"),
			},
			{
				// A port changed in DSM shows, and is never written back.
				PreConfig: func() { f.SetSecuritySetting(api, "ssh_port", 2222) },
				Config:    terminalConfig(f, reduced+"  ssh_macs = [\"hmac-sha2-512\"]\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_port", "2222"),
					inUse(f, "ssh_mac", "hmac-sha2-512"),
					sent(f, "[ssh_mac]"),
					sets(f, 2),
				),
			},
			{
				ResourceName:      "synology_terminal.test",
				ImportState:       true,
				ImportStateId:     "terminal",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_terminal.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  "synology_terminal.test",
				ImportState:   true,
				ImportStateId: "ssh",
				ExpectError:   regexp.MustCompile(`the\s+only\s+import\s+ID\s+is\s+"terminal"`),
			},
			{
				// Turning Telnet off is allowed.
				PreConfig: func() { f.SetSecuritySetting(api, "enable_telnet", true) },
				Config:    terminalConfig(f, reduced+"  telnet_enabled = false\n"),
				Check:     resource.ComposeAggregateTestCheckFunc(dsmHas(f, "enable_telnet", false), sent(f, "[enable_telnet]")),
			},
		},
	})
}

func TestTerminalRefusals(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		body string
		want string
	}{
		"telnet on":      {"  telnet_enabled = true\n", `Telnet\s+is\s+never\s+turned\s+on`},
		"port":           {"  ssh_port = 2222\n", `Invalid\s+Configuration\s+for\s+Read-Only\s+Attribute`},
		"empty list":     {"  ssh_macs = []\n", `Empty\s+ssh_macs`},
		"unknown cipher": {"  ssh_ciphers = [\"rot13\"]\n", `does\s+not\s+know\s+"rot13"\s+in\s+ssh_ciphers`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: terminalConfig(f, tc.body), ExpectError: regexp.MustCompile(tc.want)}},
			})

			if n := f.Calls(api + ".set"); n != 0 {
				t.Errorf("%d set calls; a refused configuration writes nothing", n)
			}
		})
	}
}

// DSM acknowledges and never applies: the read-back gives up with an error.
func TestTerminalIgnored(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IgnoreOnce(api + ".set")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      terminalConfig(f, "  ssh_enabled = true\n"),
			ExpectError: regexp.MustCompile(`DSM\s+accepted\s+the\s+change,\s+but\s+did\s+not\s+show\s+it`),
		}},
	})
}

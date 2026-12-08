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
				// A port changed in DSM shows, and is not written back while
				// the configuration leaves it unset.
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
				// A configured port is written alone, and lists the
				// configuration stops setting are no longer managed.
				Config: terminalConfig(f, reduced+"  ssh_port = 2200\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_port", "2200"),
					dsmHas(f, "ssh_port", 2200),
					inUse(f, "ssh_mac", "hmac-sha2-512"),
					sent(f, "[ssh_port]"),
				),
			},
			{
				// A port DSM changes outside Terraform is moved back.
				PreConfig: func() { f.SetSecuritySetting(api, "ssh_port", 22) },
				Config:    terminalConfig(f, reduced+"  ssh_port = 2200\n"),
				Check:     resource.ComposeAggregateTestCheckFunc(dsmHas(f, "ssh_port", 2200), sent(f, "[ssh_port]")),
			},
			{
				Config: terminalConfig(f, reduced+"  telnet_enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "telnet_enabled", "true"),
					dsmHas(f, "enable_telnet", true),
					sent(f, "[enable_telnet]"),
				),
			},
			{
				Config: terminalConfig(f, reduced+"  telnet_enabled = false\n"),
				Check:  resource.ComposeAggregateTestCheckFunc(dsmHas(f, "enable_telnet", false), sent(f, "[enable_telnet]")),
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
		"port zero":     {"  ssh_port = 0\n", `A\s+port\s+is\s+between\s+1\s+and\s+65535;\s+got\s+0`},
		"port too high": {"  ssh_port = 65536\n", `A\s+port\s+is\s+between\s+1\s+and\s+65535;\s+got\s+65536`},
		"port, SSH off": {"  ssh_port = 2222\n", `(?s)DSM\s+moves\s+the\s+SSH\s+port\s+only\s+while\s+SSH\s+is\s+on.*would\s+accept\s+port\s+2222\s+and\s+keep\s+22`},
		"port, SSH kept off": {
			"  ssh_enabled = false\n  ssh_port = 2222\n", `DSM\s+moves\s+the\s+SSH\s+port\s+only\s+while\s+SSH\s+is\s+on`,
		},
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

// A port another service uses is refused by DSM, which acts on nothing in
// the set: SSH stays off and keeps its port.
func TestTerminalPortInUse(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      terminalConfig(f, "  ssh_enabled = true\n  ssh_port = 5001\n"),
			ExpectError: regexp.MustCompile(`DSM\s+error\s+2403\s+\(another\s+service\s+on\s+the\s+NAS\s+uses\s+that\s+SSH\s+port\)`),
		}},
	})

	if port, ssh := f.SecuritySetting(api, "ssh_port"), f.SecuritySetting(api, "enable_ssh"); fmt.Sprint(port, ssh) != "22 false" {
		t.Errorf("DSM ssh_port %v, enable_ssh %v after a refused set; want 22 false", port, ssh)
	}
}

// Turning SSH off moves the port first, in a set of its own, since DSM
// ignores a port in a set that leaves SSH off. DSM keeps the port while SSH
// is off, so the configuration then plans nothing.
func TestTerminalPortAndSSHOff(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetSecuritySetting(api, "enable_ssh", true)

	config := terminalConfig(f, "  ssh_enabled = false\n  ssh_port = 2200\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_port", "2200"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_enabled", "false"),
					dsmHas(f, "ssh_port", 2200),
					dsmHas(f, "enable_ssh", false),
					sent(f, "[enable_ssh]"),
					sets(f, 2),
				),
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            sets(f, 2),
			},
		},
	})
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

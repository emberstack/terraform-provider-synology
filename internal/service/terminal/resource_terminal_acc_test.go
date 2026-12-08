package terminal_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func liveTerminal(body string) string {
	return acctest.LiveConfig("resource \"synology_terminal\" \"test\" {\n" + body + "}\n")
}

// TestAccTerminal turns SSH on with fewer ciphers, moves its port and turns
// Telnet on, turns both off with SSH on another port, and puts everything
// back. SSH and Telnet are off on the test DSM, so nothing depends on them.
func TestAccTerminal(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.TerminalSnapshot(t, c)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: liveTerminal(reduced + "  telnet_enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_enabled", "true"),
					resource.TestCheckResourceAttr("synology_terminal.test", "telnet_enabled", "false"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_ciphers.#", "2"),
					resource.TestCheckTypeSetElemAttr("synology_terminal.test", "ssh_ciphers.*", "chacha20-poly1305@openssh.com"),
					resource.TestCheckResourceAttrSet("synology_terminal.test", "ssh_port"),
					resource.TestCheckResourceAttrSet("synology_terminal.test", "ssh_kex_algorithms.#"),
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
				Config: liveTerminal(reduced + "  ssh_port = 2222\n  telnet_enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_port", "2222"),
					resource.TestCheckResourceAttr("synology_terminal.test", "telnet_enabled", "true"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_enabled", "true"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_ciphers.#", "2"),
				),
			},
			{
				// SSH off and another port in one apply: the port moves first.
				Config: liveTerminal("  ssh_enabled = false\n  ssh_port = 2200\n  telnet_enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_enabled", "false"),
					resource.TestCheckResourceAttr("synology_terminal.test", "telnet_enabled", "false"),
					resource.TestCheckResourceAttr("synology_terminal.test", "ssh_port", "2200"),
				),
			},
		},
	})
}

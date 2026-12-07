package terminal_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func liveTerminal(body string) string {
	return acctest.LiveConfig("resource \"synology_terminal\" \"test\" {\n" + body + "}\n")
}

// TestAccTerminal turns SSH on with fewer ciphers and puts it back. SSH is
// off on the test DSM, so nothing depends on it; Telnet stays off and the
// SSH port is never written.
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
				Config: liveTerminal("  ssh_enabled = false\n"),
				Check:  resource.TestCheckResourceAttr("synology_terminal.test", "ssh_enabled", "false"),
			},
		},
	})
}

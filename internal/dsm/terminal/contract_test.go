package terminal_test

import (
	"context"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/terminal"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

var reduced = []string{"aes256-gcm@openssh.com", "chacha20-poly1305@openssh.com"}

// contract is how SYNO.Core.Terminal answers the calls the provider makes:
// writes of single keys keep the others, and the SSH port is never sent.
// Telnet stays off.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := terminal.Get(ctx, c)
	if err != nil || len(before.Ciphers) == 0 || len(before.KexAlgorithms) == 0 || len(before.MACs) == 0 || dsmtest.True(before.TelnetEnabled) {
		t.Fatalf("terminal = %+v, %v; want the algorithm lists and Telnet off", before, err)
	}

	for _, name := range reduced {
		if !slices.Contains(terminal.Names(before.Ciphers), name) {
			t.Fatalf("sshd does not know %s", name)
		}
	}

	if err := terminal.Set(ctx, c, terminal.Write{SSHEnabled: before.SSHEnabled}); err != nil {
		t.Errorf("set of what DSM has: %v", err)
	}

	on := true
	if err := terminal.Set(ctx, c, terminal.Write{SSHEnabled: &on, Ciphers: reduced}); err != nil {
		t.Fatalf("SSH on with fewer ciphers: %v", err)
	}

	s, err := terminal.Get(ctx, c)
	if err != nil || !dsmtest.True(s.SSHEnabled) || !slices.Equal(terminal.InUse(s.Ciphers), reduced) {
		t.Errorf("after the set: SSH %v, ciphers %v, %v", dsmtest.True(s.SSHEnabled), terminal.InUse(s.Ciphers), err)
	}

	if err == nil && (*s.SSHPort != *before.SSHPort || !slices.Equal(terminal.InUse(s.KexAlgorithms), terminal.InUse(before.KexAlgorithms)) ||
		!slices.Equal(terminal.InUse(s.MACs), terminal.InUse(before.MACs)) || dsmtest.True(s.TelnetEnabled)) {
		t.Errorf("the set changed keys it did not carry: %+v", s)
	}

	if err := terminal.Set(ctx, c, terminal.Write{SSHEnabled: before.SSHEnabled, Ciphers: terminal.InUse(before.Ciphers)}); err != nil {
		t.Errorf("restore: %v", err)
	}
}

func TestTerminalContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Terminal.")
}

func TestAccTerminalContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.TerminalSnapshot(t, c)

	contract(t, c)
}

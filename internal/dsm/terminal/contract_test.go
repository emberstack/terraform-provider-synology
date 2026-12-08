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
// writes of single keys keep the others, the SSH port and Telnet included.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := terminal.Get(ctx, c)
	if err != nil || len(before.Ciphers) == 0 || len(before.KexAlgorithms) == 0 || len(before.MACs) == 0 {
		t.Fatalf("terminal = %+v, %v; want the algorithm lists", before, err)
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
		!slices.Equal(terminal.InUse(s.MACs), terminal.InUse(before.MACs)) || *s.TelnetEnabled != *before.TelnetEnabled) {
		t.Errorf("the set changed keys it did not carry: %+v", s)
	}

	// Telnet turns on and off alone, and keeps SSH as it is.
	for _, telnet := range []bool{!*before.TelnetEnabled, *before.TelnetEnabled} {
		if err := terminal.Set(ctx, c, terminal.Write{TelnetEnabled: &telnet}); err != nil {
			t.Errorf("Telnet %v: %v", telnet, err)
		}

		if s, err := terminal.Get(ctx, c); err != nil || *s.TelnetEnabled != telnet || !dsmtest.True(s.SSHEnabled) {
			t.Errorf("after Telnet %v: Telnet %v, SSH %v, %v", telnet, dsmtest.True(s.TelnetEnabled), dsmtest.True(s.SSHEnabled), err)
		}
	}

	port := int64(2222)
	if *before.SSHPort == port {
		port++
	}

	if err := terminal.Set(ctx, c, terminal.Write{SSHPort: &port}); err != nil {
		t.Errorf("SSH port alone: %v", err)
	}

	s, err = terminal.Get(ctx, c)
	if err != nil || *s.SSHPort != port || !dsmtest.True(s.SSHEnabled) || !slices.Equal(terminal.InUse(s.Ciphers), reduced) {
		t.Errorf("after the port set: port %v, SSH %v, ciphers %v, %v", s.SSHPort, dsmtest.True(s.SSHEnabled), terminal.InUse(s.Ciphers), err)
	}

	// 5001 is DSM's default HTTPS port, which the test DSM serves.
	taken := int64(5001)
	if err := terminal.Set(ctx, c, terminal.Write{SSHPort: &taken}); client.ErrorCode(err) != terminal.CodePortInUse {
		t.Errorf("SSH port %d: %v; want DSM error %d", taken, err, terminal.CodePortInUse)
	}

	if s, err := terminal.Get(ctx, c); err != nil || *s.SSHPort != port {
		t.Errorf("after the refused port: port %v, %v; want %d", s.SSHPort, err, port)
	}

	// The restore turns SSH off as it was on the test DSM, so Order moves the
	// port back first, while SSH is still on.
	sets, ok := terminal.Order(s, terminal.Write{SSHEnabled: before.SSHEnabled, SSHPort: before.SSHPort, Ciphers: terminal.InUse(before.Ciphers)})
	if !ok {
		t.Fatal("Order refused the restore")
	}

	for _, w := range sets {
		if err := terminal.Set(ctx, c, w); err != nil {
			t.Errorf("restore: %v", err)
		}
	}

	if dsmtest.True(before.SSHEnabled) {
		return
	}

	// While SSH is off, DSM acknowledges a port and keeps the old one.
	if err := terminal.Set(ctx, c, terminal.Write{SSHPort: &port}); err != nil {
		t.Errorf("SSH port %d with SSH off: %v", port, err)
	}

	if s, err := terminal.Get(ctx, c); err != nil || *s.SSHPort != *before.SSHPort || dsmtest.True(s.SSHEnabled) {
		t.Errorf("with SSH off: port %v, SSH %v, %v; want %d, off", s.SSHPort, dsmtest.True(s.SSHEnabled), err, *before.SSHPort)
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

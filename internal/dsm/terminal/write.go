package terminal

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Write is one set; nil fields are left out, so DSM keeps them.
type Write struct {
	SSHEnabled    *bool
	SSHPort       *int64
	TelnetEnabled *bool
	Ciphers       []string
	KexAlgorithms []string
	MACs          []string
}

// Order splits w into the sets DSM applies. DSM moves the SSH port only in a
// set that leaves SSH on; a set that leaves SSH off acknowledges the port and
// ignores it. So when w turns SSH off, the port goes first, in a set of its
// own. ok is false when w moves the port while SSH is off and stays off,
// which no set can do.
func Order(cur Settings, w Write) (sets []Write, ok bool) {
	if w.SSHPort == nil {
		return []Write{w}, true
	}

	now := cur.SSHEnabled != nil && *cur.SSHEnabled
	after := now

	if w.SSHEnabled != nil {
		after = *w.SSHEnabled
	}

	switch {
	case after:
		return []Write{w}, true
	case now:
		port := Write{SSHPort: w.SSHPort}
		w.SSHPort = nil

		return []Write{port, w}, true
	default:
		return nil, false
	}
}

// Set writes w.
func Set(ctx context.Context, c *client.Client, w Write) error {
	p := client.Params{}

	if w.SSHEnabled != nil {
		p["enable_ssh"] = *w.SSHEnabled
	}

	if w.SSHPort != nil {
		p["ssh_port"] = *w.SSHPort
	}

	if w.TelnetEnabled != nil {
		p["enable_telnet"] = *w.TelnetEnabled
	}

	for key, names := range map[string][]string{"ssh_cipher": w.Ciphers, "ssh_kex": w.KexAlgorithms, "ssh_mac": w.MACs} {
		if names != nil {
			p[key] = names
		}
	}

	return c.Call(ctx, MethodSet, p, nil)
}

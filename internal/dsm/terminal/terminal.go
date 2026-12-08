package terminal

import (
	"context"
	"slices"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Algorithm is one SSH algorithm DSM's sshd knows.
type Algorithm struct {
	Name  string
	InUse bool
	// SecurityLevel is DSM's rating: 0 low, 1 medium, 2 high.
	SecurityLevel   *int64
	HardwareSupport *bool
}

// Settings are DSM's terminal settings. A field DSM did not return is nil.
type Settings struct {
	SSHEnabled    *bool
	TelnetEnabled *bool
	ConsoleForbid *bool
	SSHPort       *int64
	Ciphers       []Algorithm
	KexAlgorithms []Algorithm
	MACs          []Algorithm
}

// InUse returns the names of the algorithms in use, sorted.
func InUse(list []Algorithm) []string {
	names := []string{}

	for _, a := range list {
		if a.InUse {
			names = append(names, a.Name)
		}
	}

	slices.Sort(names)

	return names
}

// Names returns every algorithm's name, sorted.
func Names(list []Algorithm) []string {
	names := make([]string, 0, len(list))
	for _, a := range list {
		names = append(names, a.Name)
	}

	slices.Sort(names)

	return names
}

// Get reads the terminal settings.
func Get(ctx context.Context, c *client.Client) (Settings, error) {
	var o dsm.Object

	if err := c.Call(ctx, MethodGet, client.Params{}, &o); err != nil {
		return Settings{}, err
	}

	s := Settings{
		SSHEnabled:    o.Bool("enable_ssh"),
		TelnetEnabled: o.Bool("enable_telnet"),
		ConsoleForbid: o.Bool("forbid_console"),
		SSHPort:       o.Int("ssh_port"),
	}

	if s.SSHEnabled == nil || s.TelnetEnabled == nil || s.SSHPort == nil {
		return Settings{}, unexpected("the reply lacks enable_ssh, enable_telnet or ssh_port")
	}

	lists := []struct {
		key string
		to  *[]Algorithm
	}{{"ssh_cipher", &s.Ciphers}, {"ssh_kex", &s.KexAlgorithms}, {"ssh_mac", &s.MACs}}

	for _, l := range lists {
		raw, ok := o[l.key]
		if !ok {
			return Settings{}, unexpected("the reply lacks " + l.key)
		}

		items, err := dsm.DecodeArray(MethodGet, raw)
		if err != nil {
			return Settings{}, err
		}

		out := make([]Algorithm, 0, len(items))

		for _, item := range items {
			name, inUse := item.String("name"), item.Bool("in_use")
			if name == nil || *name == "" || inUse == nil {
				return Settings{}, unexpected("an algorithm of " + l.key + " lacks its name or in_use")
			}

			out = append(out, Algorithm{Name: *name, InUse: *inUse, SecurityLevel: item.Int("security_level"), HardwareSupport: item.Bool("hardware_support")})
		}

		*l.to = out
	}

	return s, nil
}

func unexpected(what string) error {
	return &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: what}
}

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

package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
)

// Terminal (SYNO.Core.Terminal), as DSM 7.4.1 answers it at version 3. Its
// setting group lives in the security state; the algorithm lists are kept
// as DSM answers them, {name, in_use, hardware_support, security_level}.

const termAPI = "SYNO.Core.Terminal"

// codeTermPortInUse answers a set whose SSH port another service uses.
const codeTermPortInUse = 2403

// termAlgorithms are the algorithms of the test DSM's sshd, with the ones in
// use and DSM's security level.
var termAlgorithms = map[string][]struct {
	name  string
	inUse bool
	level int
}{
	"ssh_cipher": {
		{"3des-cbc", false, 0}, {"aes128-ctr", true, 2}, {"aes128-gcm@openssh.com", true, 2}, {"aes256-ctr", true, 2},
		{"aes256-gcm@openssh.com", true, 2}, {"chacha20-poly1305@openssh.com", true, 2},
	},
	"ssh_kex": {
		{"curve25519-sha256", true, 2}, {"diffie-hellman-group1-sha1", false, 0}, {"diffie-hellman-group14-sha256", true, 2},
		{"ecdh-sha2-nistp256", true, 1},
	},
	"ssh_mac": {
		{"hmac-md5", false, 0}, {"hmac-sha2-256", true, 2}, {"hmac-sha2-256-etm@openssh.com", true, 2}, {"hmac-sha2-512", true, 2},
	},
}

func termDefaults() map[string]any {
	group := map[string]any{"enable_ssh": false, "enable_telnet": false, "forbid_console": false, "ssh_port": 22}

	for key, list := range termAlgorithms {
		items := make([]any, 0, len(list))
		for _, a := range list {
			items = append(items, map[string]any{"name": a.name, "in_use": a.inUse, "hardware_support": false, "security_level": a.level})
		}

		group[key] = items
	}

	return group
}

func init() {
	register(map[string]API{termAPI: {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"}},
		func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
			if key != termAPI+"."+method {
				return false
			}

			f.mu.Lock()
			defer f.mu.Unlock()
			f.terminal(w, method, form)

			return true
		})
}

// TerminalAlgorithmsInUse returns the names of the algorithms in use in
// list ("ssh_cipher", "ssh_kex" or "ssh_mac"), sorted.
func (f *Fake) TerminalAlgorithmsInUse(list string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var names []string

	items, _ := f.security().groups[termAPI][list].([]any)
	for _, raw := range items {
		item := raw.(map[string]any)
		if item["in_use"] == true {
			names = append(names, item["name"].(string))
		}
	}

	slices.Sort(names)

	return names
}

// terminal serves SYNO.Core.Terminal. Callers hold f.mu.
func (f *Fake) terminal(w http.ResponseWriter, method string, form url.Values) {
	group := f.security().groups[termAPI]

	if form.Get("version") != "3" {
		replyFail(w, 104)
		return
	}

	switch method {
	case "get":
		reply := maps.Clone(group)
		for key := range termAlgorithms {
			items := []any{}
			for _, raw := range group[key].([]any) {
				items = append(items, maps.Clone(raw.(map[string]any)))
			}

			reply[key] = items
		}

		replyOK(w, reply)

		return
	case "set":
	default:
		replyFail(w, 103)
		return
	}

	p, ok := secParams(form)
	if !ok || len(p) == 0 {
		replyFail(w, 120)
		return
	}

	// DSM keeps ssh_port only from a set that leaves SSH on; one that leaves
	// SSH off answers success, keeps the old port, and checks nothing.
	sshAfter := group["enable_ssh"]
	if v, ok := p["enable_ssh"]; ok {
		sshAfter = v
	}

	if sshAfter != true {
		delete(p, "ssh_port")
	}

	lists := map[string][]string{}

	for key, v := range p {
		if _, isList := termAlgorithms[key]; isList {
			raw, ok := v.([]any)
			if !ok || len(raw) == 0 {
				replyFail(w, 120)
				return
			}

			var names []string

			for _, n := range raw {
				name, _ := n.(string)
				if !slices.ContainsFunc(group[key].([]any), func(item any) bool { return item.(map[string]any)["name"] == name }) {
					replyFail(w, 120)
					return
				}

				names = append(names, name)
			}

			lists[key] = names

			continue
		}

		switch key {
		case "enable_ssh", "enable_telnet", "forbid_console":
			if _, ok := v.(bool); !ok {
				replyFail(w, 120)
				return
			}
		case "ssh_port":
			port, ok := v.(float64)
			if !ok || port < 1 || port > 65535 {
				replyFail(w, 120)
				return
			}

			if port == 5000 || port == 5001 {
				replyFail(w, codeTermPortInUse)
				return
			}
		default:
			replyFail(w, 120)
			return
		}
	}

	for key, v := range p {
		if names, ok := lists[key]; ok {
			for _, raw := range group[key].([]any) {
				item := raw.(map[string]any)
				item["in_use"] = slices.Contains(names, item["name"].(string))
			}

			continue
		}

		group[key] = v
	}

	replyOK(w, nil)
}

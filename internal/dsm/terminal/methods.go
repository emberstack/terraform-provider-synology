// Package terminal is SYNO.Core.Terminal: DSM's SSH and Telnet services
// (Control Panel > Terminal & SNMP > Terminal).
package terminal

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const api = "SYNO.Core.Terminal"

// setTimeout bounds a set, which restarts sshd; the Control Panel waits up to
// 30 minutes for it.
const setTimeout = 5 * time.Minute

// The methods, at version 3, the highest DSM 7.4.1 advertises and the one the
// Control Panel uses: version 1 has no ssh_port, version 2 no algorithm
// lists. get answers {enable_ssh, enable_telnet, forbid_console, ssh_port,
// ssh_cipher, ssh_kex, ssh_mac}, each list holding every algorithm DSM's sshd
// knows as {name, in_use, hardware_support, security_level}. set takes any of
// those keys, the lists as the names to use; a key left out is kept. DSM
// keeps ssh_port only from a set that leaves SSH on: one that leaves SSH off
// answers success and keeps the old port, without checking the new one (see
// Order). The port is kept while SSH is off and on again. A set that leaves
// SSH on with a port another service uses answers CodePortInUse.
var (
	MethodGet = client.Method{API: api, Name: "get", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSet = client.Method{
		API: api, Name: "set", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
		Timeout: setTimeout, Codes: setCodes,
	}
)

// CodePortInUse answers a set of ssh_port to a port another service uses.
// DSM did not act on any key of the set, enable_ssh included.
const CodePortInUse = 2403

var setCodes = map[int]string{
	CodePortInUse: "another service on the NAS uses that SSH port",
}

// Methods lists every method the family calls.
var Methods = []client.Method{MethodGet, MethodSet}

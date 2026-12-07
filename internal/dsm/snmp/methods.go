// Package snmp is SYNO.Core.SNMP: DSM's SNMP agent (Control Panel > Terminal
// & SNMP > SNMP).
package snmp

import "github.com/emberstack/terraform-provider-synology/internal/client"

const api = "SYNO.Core.SNMP"

// Codes DSM answers on SYNO.Core.SNMP.
const (
	// CodeInvalid answers a set without enable_snmp, one that turns SNMP on
	// with neither v1/v2c nor v3, and one that turns SNMPv3 on without the user
	// and password it needs. DSM did not act.
	CodeInvalid = 2202
)

var setCodes = map[int]string{
	CodeInvalid: "the SNMP settings do not go together, for example SNMPv3 turned on without its user and password",
}

// The methods. get answers {enable_snmp, enable_snmp_v1v2, enable_snmp_v3,
// rocommunity, rouser, name, node0_name, node1_name, location, contact}, and
// while SNMPv3 is or was on also auth_type, enable_privacy and privacy_type;
// rocommunity is the v1/v2c community in clear text, which the family never
// keeps. set must carry enable_snmp; with SNMP on it also needs v1/v2c or
// SNMPv3, and the family always sends all three switches. Every other key left
// out is kept, passwords and community included. While SNMP is off, set
// ignores name, location and contact. A set with all three switches false
// keeps the SNMPv3 user; a set of enable_snmp false alone, sent while SNMP is
// already off, also forgets the SNMPv3 user, its protocols and the community
// (the family never sends it; the tests' restore does).
var (
	MethodGet = client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSet = client.Method{
		API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: setCodes,
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodGet, MethodSet}

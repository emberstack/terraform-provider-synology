// Package network is SYNO.Core.Network.Interface, .Ethernet, .Bond and .OVS,
// and the network part of SYNO.Core.System info: DSM's network interfaces,
// read only.
package network

import "github.com/emberstack/terraform-provider-synology/internal/client"

const (
	interfaceAPI = "SYNO.Core.Network.Interface"
	ethernetAPI  = "SYNO.Core.Network.Ethernet"
	bondAPI      = "SYNO.Core.Network.Bond"
	ovsAPI       = "SYNO.Core.Network.OVS"
	systemAPI    = "SYNO.Core.System"
)

// The methods, all reads. Interface list answers a bare array of every
// interface (Ethernet ports, bonds, PPPoE) with its address and status.
// Ethernet list v2 answers a bare array of the Ethernet ports with gateway,
// DNS, MTU, VLAN and IPv6 details. Bond list v2 answers a bare array of bonds
// with their member ports (slaves). OVS get answers {enable_ovs}. System info
// v1 with type "network" answers the host's network summary, whose nif list
// carries each port's MAC address; the provider reads nothing else from it.
var (
	MethodInterfaceList = client.Method{API: interfaceAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodEthernetList  = client.Method{API: ethernetAPI, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodBondList      = client.Method{API: bondAPI, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodOVSGet        = client.Method{API: ovsAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSystemInfo    = client.Method{API: systemAPI, Name: "info", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodInterfaceList, MethodEthernetList, MethodBondList, MethodOVSGet, MethodSystemInfo}

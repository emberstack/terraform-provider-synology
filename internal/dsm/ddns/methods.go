// Package ddns is the read side of Control Panel > External Access > DDNS:
// the external addresses DSM reports (SYNO.Core.DDNS.ExtIP) and the
// addresses of its network interfaces (SYNO.Core.DDNS.Ethernet).
package ddns

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// The methods. Both answer a bare array. ExtIP asks a Synology service on
// the Internet for the address DSM is seen from, so it can be slow, and
// answers an empty address when DSM is offline.
var (
	MethodExternalIP = client.Method{API: "SYNO.Core.DDNS.ExtIP", Name: "list", Versions: []int{2, 1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodInterfaces = client.Method{API: "SYNO.Core.DDNS.Ethernet", Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodExternalIP, MethodInterfaces}

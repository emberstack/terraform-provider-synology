// Package webdsm is DSM's own web service: the ports it serves on
// (SYNO.Core.Web.DSM, read only) and the external address it advertises in
// links (SYNO.Core.Web.DSM.External, Control Panel > External Access >
// Advanced).
//
// The family has no write of SYNO.Core.Web.DSM: DSM's own ports, domain and
// HTTPS settings are not managed.
package webdsm

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	webAPI      = "SYNO.Core.Web.DSM"
	externalAPI = "SYNO.Core.Web.DSM.External"
)

// The methods. External set takes hostname, http_port and https_port, ports
// as numbers or null; DSM shows a port it does not have by leaving the key
// out of get.
var (
	MethodWebGet      = client.Method{API: webAPI, Name: "get", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodExternalGet = client.Method{API: externalAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	// MethodExternalSet is a settings write. The hostname, when set, carries
	// the write prefix in tests.
	MethodExternalSet = client.Method{
		API: externalAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Settings: true,
		Checks: []client.Check{{Param: "hostname", Is: client.IsName, Optional: true}},
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodWebGet, MethodExternalGet, MethodExternalSet}

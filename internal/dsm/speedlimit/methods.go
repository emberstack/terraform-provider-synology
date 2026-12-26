// Package speedlimit is SYNO.Core.BandwidthControl: speed limits of local
// users and groups per file service, and each service's own switch
// (SYNO.Core.BandwidthControl.Protocol).
package speedlimit

import "github.com/emberstack/terraform-provider-synology/internal/client"

const (
	api         = "SYNO.Core.BandwidthControl"
	protocolAPI = "SYNO.Core.BandwidthControl.Protocol"
)

// CodeNoSuchPrincipal answers a get for a user or group DSM does not have.
// Its errors entry is an object, {msg}, which the provider never shows.
const CodeNoSuchPrincipal = 5301

// CodeBadService answers a Protocol set with a policy or a schedule plan DSM
// does not take.
const CodeBadService = 5300

var (
	codes         = map[int]string{CodeNoSuchPrincipal: "no such user or group"}
	protocolCodes = map[int]string{CodeBadService: "DSM does not take this policy or schedule"}
)

// The methods. get v2 takes name and owner_type ("local_user" or
// "local_group") and answers bandwidths, one row per service: name,
// owner_type, protocol, protocol_ui, policy ("notexist" until a limit was
// ever set, then "disabled", "enabled" or "scheduled"), upload_limit_1,
// download_limit_1, upload_limit_2, download_limit_2 (KB/s, 0 for no limit),
// schedule_plan (168 digits) and, for users, the limits their groups give
// (upload_result, download_result). set v1 takes bandwidths, rows of the same
// keys, and answers results, one boolean per row: false for a row DSM did not
// store (a principal it does not have, a policy it does not know, a missing
// key), while the call itself succeeds. A negative limit crashes the handler
// (HTTP 502). DSM drops a principal's rows when the principal is deleted.
//
// Protocol get takes protocol and answers {protocol, policy, schedule_plan}
// for any name, also one DSM does not have, so only the services get lists
// are used; Protocol set takes protocol, policy ("disabled", "enabled" or
// "scheduled") and schedule_plan and answers no data. A service's switch is
// a setting DSM keeps once per service.
var (
	MethodGet = client.Method{API: api, Name: "get", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodSet = client.Method{
		API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: []client.Check{{Param: "bandwidths", At: "[].name", Is: client.IsName}},
	}

	MethodProtocolGet = client.Method{API: protocolAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodProtocolSet = client.Method{API: protocolAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: protocolCodes}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodGet, MethodSet, MethodProtocolGet, MethodProtocolSet}

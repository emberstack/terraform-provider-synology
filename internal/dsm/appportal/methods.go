// Package appportal is Control Panel > Login Portal: reverse proxy rules
// (SYNO.Core.AppPortal.ReverseProxy), access control profiles
// (SYNO.Core.AppPortal.AccessControl), the login settings of DSM's
// applications (SYNO.Core.AppPortal) and the portal options
// (SYNO.Core.AppPortal.Config).
package appportal

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	rpAPI     = "SYNO.Core.AppPortal.ReverseProxy"
	aclAPI    = "SYNO.Core.AppPortal.AccessControl"
	portalAPI = "SYNO.Core.AppPortal"
	configAPI = "SYNO.Core.AppPortal.Config"
)

// Scopes the write guard registers ids in.
const (
	RuleScope    = rpAPI
	ProfileScope = aclAPI
)

// Codes DSM answers on SYNO.Core.AppPortal.ReverseProxy. Each comes with
// errors.index, the positions of the headers at fault where it applies.
const (
	// CodeBadSource answers a source host DSM does not accept, such as * or
	// an empty string: a rule for every host has a null host.
	CodeBadSource = 4152
	// CodeSourceTaken answers a create or update whose source host and port
	// another rule has. The comparison is case-sensitive.
	CodeSourceTaken = 4154
	// CodePortInUse answers a source port another service listens on, and a
	// rule for every host on a port another rule for every host has.
	CodePortInUse = 4155
	// CodeBadDestination answers a destination host DSM does not accept.
	CodeBadDestination = 4156
	// CodeNoRule answers an update of a UUID DSM does not list. A delete of
	// one succeeds and changes nothing.
	CodeNoRule = 4160
	// CodeBadHeaderName answers a custom header whose name nginx refuses,
	// such as one with a space.
	CodeBadHeaderName = 4164
	// CodeBadHeaderValue answers a custom header value nginx refuses.
	CodeBadHeaderValue = 4165
	// CodeDuplicateHeader answers two custom headers with the same name,
	// compared case-insensitively.
	CodeDuplicateHeader = 4166
	// CodeConnectTimeout, CodeReadTimeout and CodeSendTimeout answer a
	// timeout outside 1-86400 seconds.
	CodeConnectTimeout = 4168
	CodeReadTimeout    = 4169
	CodeSendTimeout    = 4170
)

// CodeProfileRefused answers every access control write DSM refuses: a name
// another profile has, an address that is not an IP address or CIDR prefix,
// or an update of a UUID DSM does not list.
const CodeProfileRefused = 403

// Codes DSM answers on SYNO.Core.AppPortal set.
const (
	CodeBadAlias = 4103
	CodeBadHTTP  = 4105
	CodeBadHTTPS = 4106
	CodeBadFQDN  = 4107
)

var (
	ruleCodes = map[int]string{
		CodeBadSource:       "the source host is not valid",
		CodeSourceTaken:     "another reverse proxy rule has this source host and port",
		CodePortInUse:       "another service uses this source port",
		CodeBadDestination:  "the destination host is not valid",
		CodeNoRule:          "no such reverse proxy rule",
		CodeBadHeaderName:   "a custom header name is not valid",
		CodeBadHeaderValue:  "a custom header value is not valid",
		CodeDuplicateHeader: "two custom headers have the same name",
		CodeConnectTimeout:  "the connect timeout is out of range",
		CodeReadTimeout:     "the read timeout is out of range",
		CodeSendTimeout:     "the send timeout is out of range",
	}
	profileCodes = map[int]string{
		CodeProfileRefused: "DSM refused the profile: its name is taken, an address is not valid, or the profile does not exist",
	}
	portalCodes = map[int]string{
		CodeBadAlias: "the alias is not valid or is used",
		CodeBadHTTP:  "the HTTP port is not valid or is used",
		CodeBadHTTPS: "the HTTPS port is not valid or is used",
		CodeBadFQDN:  "the domain is not valid or is used",
	}
)

// The methods. Every call is a POST with JSON parameters. The list methods
// answer {entries: [...]} without a total. create and update take the whole
// entry in "entry" and answer no data; DSM assigns the UUID, so a created
// rule is found again by its source. delete takes "uuids" and succeeds for
// unknown ones.
var (
	MethodRuleList = client.Method{API: rpAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: ruleCodes}
	// Rule writes carry the rule's description and source host, both named
	// with the write prefix in tests, so a test never writes a rule for every
	// host, which could answer in DSM's place; an update's UUID must have been
	// read on such a rule.
	MethodRuleCreate = client.Method{
		API: rpAPI, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Codes: ruleCodes,
		Checks: []client.Check{
			{Param: "entry", At: "description", Is: client.IsName},
			{Param: "entry", At: "frontend.fqdn", Is: client.IsName},
		},
	}
	MethodRuleUpdate = client.Method{
		API: rpAPI, Name: "update", Versions: []int{1}, Format: client.FormatJSON, Codes: ruleCodes,
		Checks: []client.Check{
			{Param: "entry", At: "UUID", Is: client.IsSeenID},
			{Param: "entry", At: "description", Is: client.IsName},
			{Param: "entry", At: "frontend.fqdn", Is: client.IsName},
		},
	}
	MethodRuleDelete = client.Method{
		API: rpAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Codes: ruleCodes,
		Checks: []client.Check{{Param: "uuids", At: "[]", Is: client.IsSeenID}},
	}

	MethodProfileList = client.Method{API: aclAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: profileCodes}
	// Profile writes carry the profile's name; their addresses must lie in
	// documentation ranges ("" is every address).
	MethodProfileCreate = client.Method{
		API: aclAPI, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Codes: profileCodes,
		Checks: []client.Check{
			{Param: "entry", At: "name", Is: client.IsName},
			{Param: "entry", At: "rules[].address", Is: client.IsDocAddress, Optional: true},
		},
	}
	MethodProfileUpdate = client.Method{
		API: aclAPI, Name: "update", Versions: []int{1}, Format: client.FormatJSON, Codes: profileCodes,
		Checks: []client.Check{
			{Param: "entry", At: "UUID", Is: client.IsSeenID},
			{Param: "entry", At: "name", Is: client.IsName},
			{Param: "entry", At: "rules[].address", Is: client.IsDocAddress, Optional: true},
		},
	}
	MethodProfileDelete = client.Method{
		API: aclAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Codes: profileCodes,
		Checks: []client.Check{{Param: "uuids", At: "[]", Is: client.IsSeenID}},
	}

	// MethodPortalList answers {portal: [...]}: every application with a
	// login portal, with additional.default_setting when asked for.
	MethodPortalList = client.Method{API: portalAPI, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead, Codes: portalCodes}
	MethodPortalGet  = client.Method{API: portalAPI, Name: "get", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead, Codes: portalCodes}
	// MethodPortalSet writes one application's whole object. It is a
	// settings write: an application always exists. Its alias, when set,
	// carries the write prefix in tests.
	MethodPortalSet = client.Method{
		API: portalAPI, Name: "set", Versions: []int{2}, Format: client.FormatJSON, Codes: portalCodes, Settings: true,
		Checks: []client.Check{{Param: "alias", Is: client.IsName, Optional: true}},
	}

	MethodConfigGet = client.Method{API: configAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodConfigSet = client.Method{API: configAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Settings: true}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodRuleList, MethodRuleCreate, MethodRuleUpdate, MethodRuleDelete,
	MethodProfileList, MethodProfileCreate, MethodProfileUpdate, MethodProfileDelete,
	MethodPortalList, MethodPortalGet, MethodPortalSet,
	MethodConfigGet, MethodConfigSet,
}

// FileStationID is File Station's application id, the one application every
// DSM lists.
const FileStationID = "SYNO.SDS.App.FileStation3.Instance"

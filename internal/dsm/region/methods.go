// Package region is Control Panel > Regional Options: the time zone and NTP
// client (SYNO.Core.Region.NTP), the date and time formats
// (SYNO.Core.Region.NTP.DateTimeFormat), DSM as an NTP server
// (SYNO.Core.Region.NTP.Server) and the languages
// (SYNO.Core.Region.Language).
package region

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiNTP      = "SYNO.Core.Region.NTP"
	apiFormat   = "SYNO.Core.Region.NTP.DateTimeFormat"
	apiServer   = "SYNO.Core.Region.NTP.Server"
	apiLanguage = "SYNO.Core.Region.Language"
)

// Lock serialises the writes that carry the date and time formats: NTP set
// must send them along with the time zone, and DateTimeFormat set writes them
// too.
const Lock = apiNTP

// CodeBadParameter answers an NTP set that lacks part of the form, such as
// one without the date and time formats.
const CodeBadParameter = 5701

// CodeNoSuchZone answers an NTP set with a time zone DSM does not have.
const CodeNoSuchZone = 5705

var ntpCodes = map[int]string{
	CodeNoSuchZone:   "DSM has no such time zone",
	CodeBadParameter: "DSM wants the whole form, such as both the date and the time format",
}

// The methods. NTP get (v2; v3 answers the same) answers the mode
// (enable_ntp: "ntp" or "manual"), the server, the time zone, the formats and
// the clock (date, hour, minute, second, now, timestamp), which the provider
// never sends back. NTP set v3, in NTP mode, takes
// {enable_ntp, server, timezone, date_format, time_format} and answers 5701
// when one is missing; it keeps only the first of several comma-separated
// servers. listzone answers {zonedata: [{display, offset, value}]}. The
// other three APIs answer and take flat objects. DateTimeFormat set wants
// both formats (5701 otherwise); NTP.Server and Language sets are sent whole
// too. Every set is a settings write.
var (
	MethodNTPGet      = client.Method{API: apiNTP, Name: "get", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodNTPSet      = client.Method{API: apiNTP, Name: "set", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: ntpCodes}
	MethodNTPListZone = client.Method{API: apiNTP, Name: "listzone", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

	MethodFormatGet = client.Method{API: apiFormat, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodFormatSet = client.Method{API: apiFormat, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: ntpCodes}

	MethodServerGet = client.Method{API: apiServer, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodServerSet = client.Method{API: apiServer, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}

	MethodLanguageGet = client.Method{API: apiLanguage, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodLanguageSet = client.Method{API: apiLanguage, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodNTPGet, MethodNTPSet, MethodNTPListZone,
	MethodFormatGet, MethodFormatSet,
	MethodServerGet, MethodServerSet,
	MethodLanguageGet, MethodLanguageSet,
}

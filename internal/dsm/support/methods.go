// Package support is remote access for Synology support and device
// analytics: SYNO.SupportService.Setting (fast support),
// SYNO.Core.SupportForm.Service (the remote support channel) and
// SYNO.Core.DataCollect (device analytics).
package support

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiService     = "SYNO.SupportService.Setting"
	apiForm        = "SYNO.Core.SupportForm.Service"
	apiDataCollect = "SYNO.Core.DataCollect"
)

// CodeFastSupportUnchanged answers a SupportService.Setting set to the value
// DSM already has.
const CodeFastSupportUnchanged = 10002

var serviceCodes = map[int]string{CodeFastSupportUnchanged: "fast support already has this value"}

// The methods. SupportService.Setting advertises versions 1 and 2, but get v2
// answers 103, so the provider uses 1; get answers {fast_support}, and set
// refuses the value DSM already has (CodeFastSupportUnchanged), so the
// provider writes it only to change it. SupportForm.Service get answers the support channel and debug
// switches; set takes enable_support_channel alone and keeps the rest.
// DataCollect get answers {enable}. Every set is a settings write.
var (
	MethodServiceGet = client.Method{API: apiService, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodServiceSet = client.Method{API: apiService, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: serviceCodes}

	MethodFormGet = client.Method{API: apiForm, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodFormSet = client.Method{API: apiForm, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}

	MethodDataCollectGet = client.Method{API: apiDataCollect, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodDataCollectSet = client.Method{API: apiDataCollect, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodServiceGet, MethodServiceSet, MethodFormGet, MethodFormSet, MethodDataCollectGet, MethodDataCollectSet}

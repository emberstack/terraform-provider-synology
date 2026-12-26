// Package upgrade is Control Panel > Update & Restore > DSM Update: DSM's
// update settings (SYNO.Core.Upgrade.Setting). It reads and writes the
// settings only: it never calls the APIs that check for, download, install
// or cancel an update (SYNO.Core.Upgrade.Server, .Patch, .PreCheck,
// .AutoUpgrade and SYNO.Core.Upgrade itself).
package upgrade

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const apiSetting = "SYNO.Core.Upgrade.Setting"

// Lock serialises the writes that send a schedule: a change to part of one
// sends the rest back as DSM has it.
const Lock = apiSetting

// CodeRefused answers a set with a policy DSM does not know, or a schedule
// that is incomplete or out of range (an hour of 24, a day of 7, no days).
// DSM changes nothing.
const CodeRefused = 100

var setCodes = map[int]string{CodeRefused: "DSM refused the update settings: an unknown update policy, or an incomplete or out-of-range schedule"}

// The methods. Setting advertises versions 1 to 4; DSM's own Update Settings
// dialog uses 4, as the provider does (v1 answers other keys). get answers
// {autoupdate_type, schedule: {week_day, hour, minute}, smart_nano_enabled};
// set takes autoupdate_type, schedule or both, keeps the one it is not sent,
// and is a settings write. A schedule is always sent whole.
var (
	MethodSettingGet = client.Method{API: apiSetting, Name: "get", Versions: []int{4}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSettingSet = client.Method{API: apiSetting, Name: "set", Versions: []int{4}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: setCodes}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodSettingGet, MethodSettingSet}

// Package systeminfo is SYNO.Core.System info: the model, DSM version, serial
// number and time zone, as Control Panel > Info Center shows them.
package systeminfo

import "github.com/emberstack/terraform-provider-synology/internal/client"

const api = "SYNO.Core.System"

// The method. info, without parameters, answers an object with model,
// firmware_ver ("DSM 7.4.1-90080 Update 2"), serial, time_zone and more:
// firmware_date, time_zone_desc, up_time, time, ram_size, the CPU, NTP and
// attached devices. DSM 7.4.1 advertises versions 1 to 3 and answers the
// same keys on each; the Info Center asks with version 1 or 3. It needs an
// administrator's session.
var MethodInfo = client.Method{API: api, Name: "info", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

// Methods lists every method the family calls.
var Methods = []client.Method{MethodInfo}

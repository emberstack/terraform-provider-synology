// Package power is Control Panel > Hardware & Power: power recovery
// (SYNO.Core.Hardware.PowerRecovery) and disk hibernation
// (SYNO.Core.Hardware.Hibernation).
package power

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiRecovery    = "SYNO.Core.Hardware.PowerRecovery"
	apiHibernation = "SYNO.Core.Hardware.Hibernation"
)

// CodeRecoveryUnsupported answers a PowerRecovery set that turns power
// recovery on where DSM cannot, as on a virtual DSM.
const CodeRecoveryUnsupported = 3741

var recoveryCodes = map[int]string{CodeRecoveryUnsupported: "this DSM cannot restart by itself after a power failure, as on a virtual DSM"}

// The methods. PowerRecovery get answers {rc_power_config}, plus a wol list,
// [{idx, enable}], on models with Wake-on-LAN, which the provider does not
// manage; set takes rc_power_config and, as DSM's form sends them, wol1,
// wol2, ... for the ports the list names. Hibernation
// get answers the idle times in minutes, the wake-up log flag, automatic
// power-off and what the model supports; set takes any of the settable keys
// and keeps the others. Both sets are settings writes.
var (
	MethodRecoveryGet = client.Method{API: apiRecovery, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodRecoverySet = client.Method{API: apiRecovery, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: recoveryCodes}

	MethodHibernationGet = client.Method{API: apiHibernation, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodHibernationSet = client.Method{API: apiHibernation, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodRecoveryGet, MethodRecoverySet, MethodHibernationGet, MethodHibernationSet}

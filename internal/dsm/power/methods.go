// Package power is Control Panel > Hardware & Power: power recovery
// (SYNO.Core.Hardware.PowerRecovery), disk hibernation
// (SYNO.Core.Hardware.Hibernation), the fan speed mode
// (SYNO.Core.Hardware.FanSpeed) and the LED brightness
// (SYNO.Core.Hardware.Led.Brightness).
package power

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiRecovery    = "SYNO.Core.Hardware.PowerRecovery"
	apiHibernation = "SYNO.Core.Hardware.Hibernation"
	apiFan         = "SYNO.Core.Hardware.FanSpeed"
	apiLED         = "SYNO.Core.Hardware.Led.Brightness"
)

// CodeRecoveryUnsupported answers a PowerRecovery set that turns power
// recovery on where DSM cannot, as on a virtual DSM.
const CodeRecoveryUnsupported = 3741

// CodeLEDUnsupported answers Led.Brightness get and get_static_data on a
// virtual DSM, which has no LEDs.
const CodeLEDUnsupported = 3790

var (
	recoveryCodes = map[int]string{CodeRecoveryUnsupported: "this DSM cannot restart by itself after a power failure, as on a virtual DSM"}
	ledCodes      = map[int]string{CodeLEDUnsupported: "this DSM has no adjustable LED brightness, as on a virtual DSM"}
)

// The methods. PowerRecovery get answers {rc_power_config}, plus a wol list,
// [{idx, enable}], on models with Wake-on-LAN, which the provider does not
// manage; set takes rc_power_config and, as DSM's form sends them, wol1,
// wol2, ... for the ports the list names. Hibernation
// get answers the idle times in minutes, the wake-up log flag, automatic
// power-off (auto_poweroff_enable) and what the model supports; set takes any
// of the settable keys and keeps the others. The provider does not manage
// automatic power-off, and no set of it was recorded. Both sets are settings
// writes.
//
// FanSpeed and Led.Brightness are the fan and LED fieldsets of the same
// General tab. A virtual DSM answers FanSpeed get with no data and
// Led.Brightness get and get_static_data with 3790, so what a NAS with fans
// and LEDs answers comes from DSM's own UI code (see hardware.go): FanSpeed get
// gives dual_fan_speed with the cool_fan and fan_type that decide which modes
// the model offers, and set takes dual_fan_speed; Led.Brightness get gives
// led_brightness and schedule, get_static_data the slider's min and max, and
// set takes led_brightness with the schedule.
var (
	MethodRecoveryGet = client.Method{API: apiRecovery, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodRecoverySet = client.Method{API: apiRecovery, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: recoveryCodes}

	MethodHibernationGet = client.Method{API: apiHibernation, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodHibernationSet = client.Method{API: apiHibernation, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}

	MethodFanGet = client.Method{API: apiFan, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodFanSet = client.Method{API: apiFan, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}

	MethodLEDGet   = client.Method{API: apiLED, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: ledCodes}
	MethodLEDRange = client.Method{API: apiLED, Name: "get_static_data", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: ledCodes}
	MethodLEDSet   = client.Method{API: apiLED, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: ledCodes}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodRecoveryGet, MethodRecoverySet, MethodHibernationGet, MethodHibernationSet,
	MethodFanGet, MethodFanSet, MethodLEDGet, MethodLEDRange, MethodLEDSet,
}

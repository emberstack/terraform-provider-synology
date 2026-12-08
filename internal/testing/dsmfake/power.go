package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Hardware & Power: power recovery (SYNO.Core.Hardware.PowerRecovery) and
// disk hibernation (SYNO.Core.Hardware.Hibernation), as a virtual DSM answers
// them: no eSATA, and no Wake-on-LAN list until SetWakeOnLAN adds one. Their
// sets keep the keys they are not sent; a recovery set takes wol1, wol2, ...
// for the ports the list names, as DSM's form sends them.
//
// The fan speed (SYNO.Core.Hardware.FanSpeed) and the LED brightness
// (SYNO.Core.Hardware.Led.Brightness) also answer as a virtual DSM, which has
// neither: FanSpeed get with no data, Led.Brightness get and get_static_data
// with 3790. SetFanControl and SetLEDControl make them answer as a NAS with
// fans and LEDs, in the shape DSM's UI code reads; no NAS with them was
// recorded. A set to a DSM without them fails the test: the provider refuses
// before sending.

func init() {
	addSettingsGroup("SYNO.Core.Hardware.PowerRecovery", map[string]any{"rc_power_config": false}, "rc_power_config")
	addSettingsGroup("SYNO.Core.Hardware.Hibernation", map[string]any{
		"auto_poweroff_enable":      false,
		"enable_log":                false,
		"eunit_deep_sleep":          0.0,
		"eunit_dsleep_blacklist":    "none",
		"hibernation_blacklist":     "none",
		"internal_hd_idletime":      0.0,
		"sata_dsleep_blacklist":     "none",
		"support_esata":             "no",
		"support_eunit_deep_sleep":  false,
		"support_eunit_switch_mode": true,
		"usb_idletime":              0.0,
	}, "internal_hd_idletime", "usb_idletime", "enable_log")

	register(map[string]API{
		"SYNO.Core.Hardware.PowerRecovery": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		if key != "SYNO.Core.Hardware.PowerRecovery."+method {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		f.powerRecovery(w, method, form)

		return true
	})

	hibernation := map[string]API{
		"SYNO.Core.Hardware.Hibernation": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}

	register(hibernation, settingsHandler(hibernation))

	register(map[string]API{
		"SYNO.Core.Hardware.FanSpeed":       {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Hardware.Led.Brightness": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch key {
		case "SYNO.Core.Hardware.FanSpeed." + method:
			f.mu.Lock()
			defer f.mu.Unlock()
			f.fanSpeed(w, method, form)
		case "SYNO.Core.Hardware.Led.Brightness." + method:
			f.mu.Lock()
			defer f.mu.Unlock()
			f.ledBrightness(w, method, form)
		default:
			return false
		}

		return true
	})
}

// fanControl is a NAS's fan speed setting: cool_fan, fan_type and the mode.
type fanControl struct {
	coolFan string
	fanType int64
	mode    string
}

// ledControl is a NAS's LED brightness setting: the slider's range, the
// brightness and the schedule.
type ledControl struct {
	min, max, brightness int64
	schedule             string
}

// fan returns the fan speed setting, nil on a DSM without fan control.
// Callers hold f.mu.
func (f *Fake) fan() **fanControl {
	return familyState(f, "power:fan", func() **fanControl { return new(*fanControl) })
}

// led returns the LED brightness setting, nil on a DSM without adjustable
// LEDs. Callers hold f.mu.
func (f *Fake) led() **ledControl {
	return familyState(f, "power:led", func() **ledControl { return new(*ledControl) })
}

// offers reports whether DSM's form offers mode for cool_fan and fan_type.
func (fc *fanControl) offers(mode string) bool {
	if fc.coolFan == "no" {
		return mode == "highfan" || mode == "lowfan"
	}

	bit := map[string]int64{"coolfan": 1, "quietfan": 2, "quietstopfan": 4, "fullfan": 8}[mode]
	if fc.coolFan == "single" && (mode == "coolfan" || mode == "quietstopfan") {
		return false
	}

	return bit != 0 && fc.fanType&bit != 0
}

// fanSpeed serves FanSpeed get and set. Callers hold f.mu.
func (f *Fake) fanSpeed(w http.ResponseWriter, method string, form url.Values) {
	fc := *f.fan()

	switch method {
	case "get":
		if fc == nil {
			replyOK(w, nil)
			return
		}

		replyOK(w, map[string]any{
			"all_disk_temp_fail": "no", "cool_fan": fc.coolFan, "dual_fan_speed": fc.mode,
			"fan_support_adjust_by_ext_nic": "no", "fan_type": fc.fanType,
		})
	case "set":
		mode, ok := jsonValue[string](form, "dual_fan_speed")

		switch {
		case fc == nil:
			f.t.Errorf("dsmfake: SYNO.Core.Hardware.FanSpeed.set to a DSM without fan control, which the provider never sends")
		case len(paramKeys(form)) != 1 || !ok:
			f.t.Errorf("dsmfake: SYNO.Core.Hardware.FanSpeed.set takes dual_fan_speed alone, as a JSON string; got %v", paramKeys(form))
		case !fc.offers(mode):
			f.t.Errorf("dsmfake: SYNO.Core.Hardware.FanSpeed.set with %q, which this model does not offer", mode)
		default:
			fc.mode = mode
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// ledBrightness serves Led.Brightness get, get_static_data and set. Callers
// hold f.mu.
func (f *Fake) ledBrightness(w http.ResponseWriter, method string, form url.Values) {
	lc := *f.led()
	if lc == nil && (method == "get" || method == "get_static_data") {
		replyFail(w, 3790)
		return
	}

	switch method {
	case "get":
		replyOK(w, map[string]any{"led_brightness": lc.brightness, "schedule": lc.schedule})
	case "get_static_data":
		replyOK(w, map[string]any{"max": lc.max, "min": lc.min})
	case "set":
		if lc == nil {
			f.t.Errorf("dsmfake: SYNO.Core.Hardware.Led.Brightness.set to a DSM without adjustable LEDs, which the provider never sends")
			replyFail(w, 3790)

			return
		}

		level, ok := jsonValue[int64](form, "led_brightness")
		schedule, sent := jsonValue[string](form, "schedule")

		switch {
		case len(paramKeys(form)) != 2 || !ok || !sent:
			f.t.Errorf("dsmfake: SYNO.Core.Hardware.Led.Brightness.set takes led_brightness and schedule, as DSM's form sends them; got %v", paramKeys(form))
		case level < lc.min || level > lc.max:
			f.t.Errorf("dsmfake: SYNO.Core.Hardware.Led.Brightness.set with %d, outside %d to %d", level, lc.min, lc.max)
		case schedule != lc.schedule:
			f.t.Errorf("dsmfake: SYNO.Core.Hardware.Led.Brightness.set changed the schedule, which the provider sends back unchanged")
		default:
			lc.brightness = level
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// SetFanControl makes FanSpeed answer as a NAS with fans: coolFan and
// fanType as get reports them (fanType's bits: 1 Cool, 2 Quiet, 4 Low-power,
// 8 Full-speed), in mode.
func (f *Fake) SetFanControl(coolFan string, fanType int64, mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	*f.fan() = &fanControl{coolFan: coolFan, fanType: fanType, mode: mode}
}

// FanMode reports the fan speed mode, "" on a DSM without fan control.
func (f *Fake) FanMode() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if fc := *f.fan(); fc != nil {
		return fc.mode
	}

	return ""
}

// SetLEDControl makes Led.Brightness answer as a NAS with adjustable LEDs:
// a slider from 0 to max, at brightness, with schedule.
func (f *Fake) SetLEDControl(maxLevel, brightness int64, schedule string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	*f.led() = &ledControl{max: maxLevel, brightness: brightness, schedule: schedule}
}

// LEDBrightness reports the LED brightness, -1 on a DSM without adjustable
// LEDs.
func (f *Fake) LEDBrightness() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	if lc := *f.led(); lc != nil {
		return lc.brightness
	}

	return -1
}

// wakeOnLAN returns the ports' Wake-on-LAN switches by idx. Callers hold
// f.mu.
func (f *Fake) wakeOnLAN() map[int64]bool {
	return *familyState(f, "power:wol", func() *map[int64]bool { return &map[int64]bool{} })
}

// powerRecovery serves PowerRecovery get and set. Callers hold f.mu.
func (f *Fake) powerRecovery(w http.ResponseWriter, method string, form url.Values) {
	const api = "SYNO.Core.Hardware.PowerRecovery"

	wol := f.wakeOnLAN()

	switch method {
	case "get":
		reply := cloneJSON(f.settingsGroupOf(api).values)

		if len(wol) > 0 {
			list := []map[string]any{}
			for _, port := range slices.Sorted(maps.Keys(wol)) {
				list = append(list, map[string]any{"idx": port, "enable": wol[port]})
			}

			reply["wol"] = list
		}

		replyOK(w, reply)
	case "set":
		rest, ports := url.Values{}, map[int64]bool{}

		for key, values := range form {
			n, err := strconv.ParseInt(strings.TrimPrefix(key, "wol"), 10, 64)
			if !strings.HasPrefix(key, "wol") || err != nil {
				rest[key] = values
				continue
			}

			on, ok := jsonValue[bool](form, key)
			if _, listed := wol[n]; !ok || !listed {
				replyFail(w, 120)
				return
			}

			ports[n] = on
		}

		if f.settingsWrite(w, f.settingsGroupOf(api), rest) {
			maps.Copy(wol, ports)
			replyOK(w, nil)
		}
	default:
		replyFail(w, 103)
	}
}

// SetWakeOnLAN lists port, DSM's idx from 1, in PowerRecovery's Wake-on-LAN
// list with its switch, as a model with Wake-on-LAN answers.
func (f *Fake) SetWakeOnLAN(port int64, enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.wakeOnLAN()[port] = enabled
}

// WakeOnLAN reports port's Wake-on-LAN switch, and whether DSM lists it.
func (f *Fake) WakeOnLAN(port int64) (enabled, listed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	enabled, listed = f.wakeOnLAN()[port]

	return enabled, listed
}

// settingsHandler serves the setting groups of apis with serveSettings.
func settingsHandler(apis map[string]API) func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
	return func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := key[:len(key)-len(method)-1]
		if _, ok := apis[api]; !ok {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		f.serveSettings(w, api, method, form)

		return true
	}
}

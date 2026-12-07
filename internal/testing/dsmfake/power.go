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

package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
)

// SYNO.Core.System info without parameters: what DSM reports about itself,
// as the Info Center reads it. The fake reports a DSM of the tested release;
// SetSystemInfo changes a field. A call with parameters, such as a type,
// asks for another part of the information and is left to the family that
// serves it; this file is named so that it registers first.

func init() {
	register(map[string]API{
		"SYNO.Core.System": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		if key != "SYNO.Core.System.info" {
			return false
		}

		// The overview has no parameters; a typed call belongs to another
		// family, or is answered 103 when none serves it.
		if len(paramKeys(form)) != 0 {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		replyOK(w, maps.Clone(f.systemInfo().fields))

		return true
	})
}

// systemInfoState holds the fields info answers.
type systemInfoState struct {
	fields map[string]any
}

// systemInfo returns the fields info answers. Callers hold f.mu.
func (f *Fake) systemInfo() *systemInfoState {
	return familyState(f, "systeminfo", func() *systemInfoState {
		return &systemInfoState{fields: map[string]any{
			"model":          "DS923+",
			"firmware_ver":   "DSM 7.4.1-90080 Update 2",
			"firmware_date":  "2026/11/20",
			"serial":         "0000FAKE0000",
			"time_zone":      "Amsterdam",
			"time_zone_desc": "(GMT+01:00) Amsterdam, Berlin, Rome, Stockholm, Vienna",
			"up_time":        "1:02:03",
			"time":           "2026-12-01 12:00:00",
			"ram_size":       4096,
			"enabled_ntp":    true,
			"ntp_server":     "time.example.com",
		}}
	})
}

// SetSystemInfo sets a field of SYNO.Core.System info's reply, such as
// "firmware_ver", as a DSM of another release or model would answer it. A nil
// value removes the field.
func (f *Fake) SetSystemInfo(key string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	info := f.systemInfo()
	if value == nil {
		delete(info.fields, key)
		return
	}

	info.fields[key] = value
}

package dsmfake

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Regional options. The time zone, the NTP server and the date and time
// formats live in SYNO.Core.Region.NTP, whose get also answers the clock;
// SYNO.Core.Region.NTP.DateTimeFormat reads and writes the same two formats.
// NTP set wants the whole form (5701 otherwise) and keeps only the first of
// several comma-separated servers, as DSM 7.4.1 does.

const (
	// codeNTPBadParameter answers an NTP set that lacks part of the form.
	codeNTPBadParameter = 5701
	// codeNTPNoSuchZone answers one with a time zone DSM does not have.
	codeNTPNoSuchZone = 5705
)

// fakeZones are the zones the fake's listzone answers.
var fakeZones = []map[string]any{
	{"display": "(GMT-08:00) Pacific Time (US & Canada); Tijuana", "offset": -28800, "value": "Pacific"},
	{"display": "(GMT) Greenwich Mean Time: Dublin, Edinburgh, Lisbon, London", "offset": 0, "value": "London"},
	{"display": "(GMT+02:00) Athens, Istanbul, Minsk", "offset": 7200, "value": "Athens"},
	{"display": "(GMT+02:00) Helsinki, Kyiv, Riga, Sofia, Tallinn, Vilnius", "offset": 7200, "value": "Helsinki"},
}

var ntpForm = []string{"enable_ntp", "server", "timezone", "date_format", "time_format"}

func init() {
	addSettingsGroup("SYNO.Core.Region.NTP", map[string]any{
		"date_format": "m/d/Y", "enable_ntp": "ntp", "server": "time.google.com", "time_format": "H:i", "timezone": "Athens",
	}, ntpForm...)
	addSettingsGroup("SYNO.Core.Region.NTP.Server", map[string]any{"enable": false}, "enable")
	addSettingsGroup("SYNO.Core.Region.Language", map[string]any{"codepage": "enu", "language": "def", "maillang": "enu"}, "codepage", "language", "maillang")

	register(map[string]API{
		"SYNO.Core.Region.NTP":                {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"},
		"SYNO.Core.Region.NTP.DateTimeFormat": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Region.NTP.Server":         {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Region.Language":           {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api, ok := strings.CutSuffix(key, "."+method)
		if !ok || !strings.HasPrefix(api, "SYNO.Core.Region.") {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		switch api {
		case "SYNO.Core.Region.NTP":
			f.ntp(w, method, form)
		case "SYNO.Core.Region.NTP.DateTimeFormat":
			f.dateTimeFormat(w, method, form)
		default:
			f.serveSettings(w, api, method, form)
		}

		return true
	})
}

func (f *Fake) ntp(w http.ResponseWriter, method string, form url.Values) {
	g := f.settingsGroupOf("SYNO.Core.Region.NTP")

	switch method {
	case "get":
		reply := cloneJSON(g.values)
		reply["date"] = "2026/1/1"
		reply["hour"], reply["minute"], reply["second"] = 12, 0, 0
		reply["now"] = "Thu Jan  1 12:00:00 2026\n"
		reply["timestamp"] = 1767268800
		replyOK(w, reply)
	case "listzone":
		replyOK(w, map[string]any{"zonedata": fakeZones})
	case "set":
		for _, key := range ntpForm {
			if form.Get(key) == "" {
				replyFail(w, codeNTPBadParameter)
				return
			}
		}

		if zone, _ := jsonValue[string](form, "timezone"); !slices.ContainsFunc(fakeZones, func(z map[string]any) bool { return z["value"] == zone }) {
			replyFail(w, codeNTPNoSuchZone)
			return
		}

		if !f.settingsWrite(w, g, form) {
			return
		}

		if server, _ := g.values["server"].(string); strings.Contains(server, ",") {
			g.values["server"], _, _ = strings.Cut(server, ",")
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// dateTimeFormat serves the formats NTP holds.
func (f *Fake) dateTimeFormat(w http.ResponseWriter, method string, form url.Values) {
	g := f.settingsGroupOf("SYNO.Core.Region.NTP")

	switch method {
	case "get":
		replyOK(w, map[string]any{"date_format": g.values["date_format"], "time_format": g.values["time_format"]})
	case "set":
		if form.Get("date_format") == "" || form.Get("time_format") == "" {
			replyFail(w, codeNTPBadParameter)
			return
		}

		formats := &settingsGroup{values: g.values, settable: []string{"date_format", "time_format"}}
		if f.settingsWrite(w, formats, form) {
			replyOK(w, nil)
		}
	default:
		replyFail(w, 103)
	}
}

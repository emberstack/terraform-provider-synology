package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// DSM Update's settings (SYNO.Core.Upgrade.Setting), as the test DSM answers
// them. set takes autoupdate_type, schedule or both and keeps the one it is
// not sent; it answers 100 and changes nothing for a policy DSM does not know,
// or a schedule that lacks a part or has a day, hour or minute out of range,
// and stores week_day sorted, as DSM does. The fake also advertises the APIs
// that check for, download, install and cancel updates, as DSM does, and
// fails the test on any call to one of them: the provider never makes one.

// upgradeAPI is the update settings' API.
const upgradeAPI = "SYNO.Core.Upgrade.Setting"

// upgradePolicies are the autoupdate_type values DSM's dialog offers.
var upgradePolicies = []string{"hotfix-security", "hotfix", "notify"}

// upgradeActionAPIs are the update APIs the provider must never call, as DSM
// 7.4.1 advertises them.
var upgradeActionAPIs = map[string]API{
	"SYNO.Core.Upgrade":                      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	"SYNO.Core.Upgrade.AutoUpgrade":          {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	"SYNO.Core.Upgrade.AutoUpgrade.Security": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	"SYNO.Core.Upgrade.Patch":                {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	"SYNO.Core.Upgrade.PreCheck":             {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	"SYNO.Core.Upgrade.Server":               {Path: "entry.cgi", MinVersion: 1, MaxVersion: 4, RequestFormat: "JSON"},
	"SYNO.Core.Upgrade.Server.Download":      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
}

func init() {
	addSettingsGroup(upgradeAPI, map[string]any{
		"autoupdate_type":    "notify",
		"schedule":           map[string]any{"hour": 6.0, "minute": 35.0, "week_day": "0"},
		"smart_nano_enabled": true,
	}, "autoupdate_type", "schedule")

	apis := map[string]API{upgradeAPI: {Path: "entry.cgi", MinVersion: 1, MaxVersion: 4, RequestFormat: "JSON"}}
	for name, api := range upgradeActionAPIs {
		apis[name] = api
	}

	register(apis, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if _, ok := apis[api]; !ok {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		if api != upgradeAPI {
			f.t.Errorf("dsmfake: %s; the provider never checks for, downloads, installs or cancels an update", key)
			replyFail(w, 103)

			return true
		}

		f.upgradeSetting(w, method, form)

		return true
	})
}

// upgradeSetting serves Setting get and set. Callers hold f.mu.
func (f *Fake) upgradeSetting(w http.ResponseWriter, method string, form url.Values) {
	g := f.settingsGroupOf(upgradeAPI)

	switch method {
	case "get":
		replyOK(w, cloneJSON(g.values))
	case "set":
		if p, ok := jsonValue[string](form, "autoupdate_type"); form.Has("autoupdate_type") && (!ok || !slices.Contains(upgradePolicies, p)) {
			replyFail(w, 100)
			return
		}

		if form.Has("schedule") {
			s, ok := jsonValue[map[string]any](form, "schedule")

			days, valid := upgradeDays(s["week_day"])
			if !ok || !valid || len(s) != 3 || !upgradeInRange(s["hour"], 23) || !upgradeInRange(s["minute"], 59) {
				replyFail(w, 100)
				return
			}

			s["week_day"] = days

			normalised, err := json.Marshal(s)
			if err != nil {
				panic(err)
			}

			form = cloneJSON(form)
			form.Set("schedule", string(normalised))
		}

		if f.settingsWrite(w, g, form) {
			replyOK(w, nil)
		}
	default:
		replyFail(w, 103)
	}
}

// upgradeDays reads a week_day value: days 0 to 6, at least one, joined with
// commas. It returns them sorted and without repeats, as DSM stores them.
func upgradeDays(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || s == "" {
		return "", false
	}

	var days []int

	for part := range strings.SplitSeq(s, ",") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 6 {
			return "", false
		}

		days = append(days, n)
	}

	slices.Sort(days)

	out := []string{}
	for _, d := range slices.Compact(days) {
		out = append(out, strconv.Itoa(d))
	}

	return strings.Join(out, ","), true
}

// upgradeInRange reports whether v is a whole JSON number from 0 to limit.
func upgradeInRange(v any, limit float64) bool {
	n, ok := v.(float64)
	return ok && n >= 0 && n <= limit && n == float64(int(n))
}

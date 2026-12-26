package dsmfake

import (
	"encoding/json"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Speed limits (SYNO.Core.BandwidthControl) of local users and groups per
// service, and each service's switch (SYNO.Core.BandwidthControl.Protocol).
// A principal's row reads "notexist" until a limit is set; set answers a
// result per row, false for a row it does not store. A negative limit, which
// crashes DSM's handler, fails the test.

var speedLimitProtocols = []string{"FileStation", "FTP", "NetworkBackup"}

type speedLimitState struct {
	// rows holds stored rows by owner type, name and protocol, joined with
	// "|".
	rows map[string]map[string]any
	// services holds each service's switch.
	services map[string]map[string]any
}

func init() {
	register(map[string]API{
		"SYNO.Core.BandwidthControl":          {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.BandwidthControl.Protocol": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		if !strings.HasPrefix(key, "SYNO.Core.BandwidthControl.") {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		if strings.HasPrefix(key, "SYNO.Core.BandwidthControl.Protocol.") {
			f.speedLimitService(w, method, form)
		} else {
			f.speedLimit(w, method, form)
		}

		return true
	})
}

func (f *Fake) speedLimits() *speedLimitState {
	return familyState(f, "speedlimit", func() *speedLimitState {
		s := &speedLimitState{rows: map[string]map[string]any{}, services: map[string]map[string]any{}}
		for _, p := range speedLimitProtocols {
			s.services[p] = map[string]any{"protocol": p, "policy": "disabled", "schedule_plan": strings.Repeat("1", 168)}
		}

		return s
	})
}

// speedLimitOwner returns the principal type ActionPriv-style for an owner
// type, or "".
func speedLimitOwner(ownerType string) string {
	switch ownerType {
	case "local_user":
		return "user"
	case "local_group":
		return "group"
	}

	return ""
}

func (f *Fake) speedLimitRow(owner, name, protocol string) map[string]any {
	row := map[string]any{
		"name": name, "owner_type": owner, "protocol": protocol, "protocol_ui": protocol, "policy": "notexist",
		"upload_limit_1": 0, "download_limit_1": 0, "upload_limit_2": 0, "download_limit_2": 0, "schedule_plan": strings.Repeat("1", 168),
	}

	if stored, ok := f.speedLimits().rows[owner+"|"+name+"|"+protocol]; ok {
		for k, v := range stored {
			row[k] = v
		}
	}

	if owner == "local_user" {
		row["upload_result"], row["download_result"] = 0, 0
		if row["policy"] == "enabled" {
			row["upload_result"], row["download_result"] = row["upload_limit_1"], row["download_limit_1"]
		}
	}

	return row
}

// speedLimit serves SYNO.Core.BandwidthControl get and set. Callers hold
// f.mu.
func (f *Fake) speedLimit(w http.ResponseWriter, method string, form url.Values) {
	switch method {
	case "get":
		f.readHooks("SYNO.Core.BandwidthControl.get")

		var name, owner string
		if json.Unmarshal([]byte(form.Get("name")), &name) != nil || json.Unmarshal([]byte(form.Get("owner_type")), &owner) != nil {
			f.t.Errorf("dsmfake: SYNO.Core.BandwidthControl.get name and owner_type must be JSON strings")
			replyFail(w, 101)
			return
		}

		if !f.principalExists(speedLimitOwner(owner), name) {
			replyFail(w, 5301)
			return
		}

		rows := make([]map[string]any, 0, len(speedLimitProtocols))
		for _, p := range speedLimitProtocols {
			rows = append(rows, f.speedLimitRow(owner, name, p))
		}

		replyOK(w, map[string]any{"bandwidths": rows})
	case "set":
		var rows []map[string]any
		if err := json.Unmarshal([]byte(form.Get("bandwidths")), &rows); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.BandwidthControl.set bandwidths is not a JSON array of objects")
			replyFail(w, 101)
			return
		}

		if negativeSpeedLimit(rows) {
			f.t.Errorf("dsmfake: SYNO.Core.BandwidthControl.set with a negative limit, which crashes DSM's handler")
			replyFail(w, 101)
			return
		}

		results := make([]bool, 0, len(rows))
		for _, row := range rows {
			results = append(results, f.storeSpeedLimit(row))
		}

		replyOK(w, map[string]any{"results": results})
	default:
		replyFail(w, 103)
	}
}

// speedLimitKeys are the four limits of a row.
var speedLimitKeys = []string{"upload_limit_1", "download_limit_1", "upload_limit_2", "download_limit_2"}

// fakeSpeedPlan reports whether DSM takes plan: one of 0, 1 and 2 for each hour
// of the week.
func fakeSpeedPlan(plan string) bool {
	return len(plan) == 168 && strings.Trim(plan, "012") == ""
}

// negativeSpeedLimit reports whether a row holds a negative limit.
func negativeSpeedLimit(rows []map[string]any) bool {
	for _, row := range rows {
		for _, key := range speedLimitKeys {
			if n, ok := row[key].(float64); ok && n < 0 {
				return true
			}
		}
	}

	return false
}

// storeSpeedLimit stores one row and reports whether DSM would. Callers hold
// f.mu.
func (f *Fake) storeSpeedLimit(row map[string]any) bool {
	for _, key := range []string{"name", "owner_type", "protocol", "policy", "upload_limit_1", "download_limit_1", "upload_limit_2", "download_limit_2", "schedule_plan"} {
		if _, ok := row[key]; !ok {
			return false
		}
	}

	name, _ := row["name"].(string)
	owner, _ := row["owner_type"].(string)
	protocol, _ := row["protocol"].(string)
	policy, _ := row["policy"].(string)

	if !f.principalExists(speedLimitOwner(owner), name) {
		return false
	}

	switch policy {
	case "disabled", "enabled", "scheduled":
	case "notexist":
		// DSM stores "notexist" as disabled.
		policy = "disabled"
	default:
		return false
	}

	known := false
	for _, p := range speedLimitProtocols {
		known = known || p == protocol
	}

	if !known {
		return false
	}

	plan, _ := row["schedule_plan"].(string)
	if !fakeSpeedPlan(plan) {
		return false
	}

	stored := map[string]any{"policy": policy, "schedule_plan": row["schedule_plan"]}
	for _, key := range speedLimitKeys {
		n, ok := row[key].(float64)
		if !ok || n > math.MaxInt32 {
			return false
		}

		stored[key] = int64(n)
	}

	f.speedLimits().rows[owner+"|"+name+"|"+protocol] = stored

	return true
}

// speedLimitService serves SYNO.Core.BandwidthControl.Protocol get and set.
// Callers hold f.mu.
func (f *Fake) speedLimitService(w http.ResponseWriter, method string, form url.Values) {
	var protocol string
	if err := json.Unmarshal([]byte(form.Get("protocol")), &protocol); err != nil {
		f.t.Errorf("dsmfake: SYNO.Core.BandwidthControl.Protocol.%s protocol is not a JSON string", method)
		replyFail(w, 101)
		return
	}

	services := f.speedLimits().services
	if services[protocol] == nil {
		// DSM answers any name.
		services[protocol] = map[string]any{"protocol": protocol, "policy": "disabled", "schedule_plan": strings.Repeat("1", 168)}
	}

	switch method {
	case "get":
		replyOK(w, services[protocol])
	case "set":
		next := map[string]any{}

		for _, key := range []string{"policy", "schedule_plan"} {
			if raw, ok := form[key]; ok {
				var v string
				if err := json.Unmarshal([]byte(raw[0]), &v); err != nil {
					f.t.Errorf("dsmfake: SYNO.Core.BandwidthControl.Protocol.set %s is not a JSON string", key)
					replyFail(w, 101)
					return
				}

				if key == "policy" && !slices.Contains([]string{"disabled", "enabled", "scheduled"}, v) || key == "schedule_plan" && !fakeSpeedPlan(v) {
					replyFail(w, 5300)
					return
				}

				next[key] = v
			}
		}

		maps.Copy(services[protocol], next)

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// SpeedLimit returns a principal's row for a service, as get answers it.
func (f *Fake) SpeedLimit(ownerType, name, protocol string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.speedLimitRow(ownerType, name, protocol)
}

// SetSpeedLimit stores a principal's limit for a service, as an
// administrator would in DSM: policy, then the four limits.
func (f *Fake) SetSpeedLimit(ownerType, name, protocol, policy string, limits ...int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.storeSpeedLimitRow(ownerType, name, protocol, policy, limits...)
}

// SetSpeedLimitOnRead stores a principal's limit, as SetSpeedLimit does,
// right before the nth limits get from now answers.
func (f *Fake) SetSpeedLimitOnRead(nth int, ownerType, name, protocol, policy string, limits ...int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.BandwidthControl.get", nth, func() { f.storeSpeedLimitRow(ownerType, name, protocol, policy, limits...) })
}

// storeSpeedLimitRow is SetSpeedLimit. Callers hold f.mu.
func (f *Fake) storeSpeedLimitRow(ownerType, name, protocol, policy string, limits ...int64) {
	stored := map[string]any{"policy": policy, "schedule_plan": strings.Repeat("1", 168), "upload_limit_1": int64(0), "download_limit_1": int64(0), "upload_limit_2": int64(0), "download_limit_2": int64(0)}
	for i, key := range speedLimitKeys {
		if i < len(limits) {
			stored[key] = limits[i]
		}
	}

	f.speedLimits().rows[ownerType+"|"+name+"|"+protocol] = stored
}

// SpeedLimitService returns a service's switch: policy and schedule.
func (f *Fake) SpeedLimitService(protocol string) (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.speedLimits().services[protocol]

	return s["policy"].(string), s["schedule_plan"].(string)
}

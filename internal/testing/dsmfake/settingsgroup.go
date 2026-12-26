package dsmfake

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
)

// Setting groups DSM keeps once, such as Resource Monitor's settings or the
// regional options: get answers the group, set stores the keys it is sent and
// keeps the others. The fake refuses a key the group cannot take, or a value
// of another JSON type than the one it holds, with 120, as DSM refuses a bad
// parameter. Values are kept as JSON decodes them: numbers are float64.

// settingsGroup is one setting group.
type settingsGroup struct {
	values map[string]any
	// settable are the keys set takes; other keys get answers are computed
	// by DSM.
	settable []string
}

// settingsDefaults are the groups' values on a new fake, as the test DSM
// answered them, by API. Family files add theirs from init.
var settingsDefaults = map[string]settingsGroup{}

// addSettingsGroup registers the group api with its initial values and the
// keys set takes. Family files call it from init.
func addSettingsGroup(api string, values map[string]any, settable ...string) {
	settingsDefaults[api] = settingsGroup{values: values, settable: settable}
}

// settingsGroupOf returns the fake's copy of the group api. Callers hold f.mu.
func (f *Fake) settingsGroupOf(api string) *settingsGroup {
	return familyState(f, "settings:"+api, func() *settingsGroup {
		d, ok := settingsDefaults[api]
		if !ok {
			f.t.Errorf("dsmfake: no setting group %s", api)
		}

		return &settingsGroup{values: cloneJSON(d.values), settable: d.settable}
	})
}

// cloneJSON deep-copies a JSON value.
func cloneJSON[T any](v T) T {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}

	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}

	return out
}

// sameJSONKind reports whether a and b decode to the same JSON type.
func sameJSONKind(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return reflect.TypeOf(a) == reflect.TypeOf(b)
}

// settingsWrite stores the parameters of a set request in g, after checking
// every key and type. It reports false, having answered 120, when one is bad.
func (f *Fake) settingsWrite(w http.ResponseWriter, g *settingsGroup, form url.Values) bool {
	updates := map[string]any{}

	for key := range form {
		switch key {
		case "api", "version", "method", "_sid":
			continue
		}

		var v any
		if err := json.Unmarshal([]byte(form.Get(key)), &v); err != nil || !slices.Contains(g.settable, key) || !sameJSONKind(v, g.values[key]) {
			replyFail(w, 120)
			return false
		}

		updates[key] = v
	}

	maps.Copy(g.values, updates)

	return true
}

// serveSettings answers get and set of the group api.
func (f *Fake) serveSettings(w http.ResponseWriter, api, method string, form url.Values) {
	g := f.settingsGroupOf(api)

	switch method {
	case "get":
		replyOK(w, cloneJSON(g.values))
	case "set":
		if f.settingsWrite(w, g, form) {
			replyOK(w, nil)
		}
	default:
		replyFail(w, 103)
	}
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

// Settings returns a copy of the fake's setting group api, such as
// "SYNO.ResourceMonitor.Setting", as get would answer it.
func (f *Fake) Settings(api string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return cloneJSON(f.settingsGroupOf(api).values)
}

// ChangeSetting changes one value of the group api, as a change made in DSM
// would. Numbers are given as float64, as JSON decodes them.
func (f *Fake) ChangeSetting(api, key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.settingsGroupOf(api).values[key] = cloneJSON(v)
}

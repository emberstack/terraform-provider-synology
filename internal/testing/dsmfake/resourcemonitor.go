package dsmfake

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Resource Monitor: its settings (SYNO.ResourceMonitor.Setting) and alarm
// rules (SYNO.ResourceMonitor.EventRule). A rule's id is built from its
// type, service, resource and severity, such as "0_general_0_0", so DSM keeps
// one rule for each and refuses a second with 6106. A rule is created by set
// without an id and changed by set with one.

// codeRuleExists answers a set that would duplicate a rule.
const codeRuleExists = 6106

type fakeRule struct {
	ID        string `json:"id"`
	Hash      string `json:"hash"`
	Type      int64  `json:"type"`
	Service   string `json:"service"`
	Name      string `json:"name"`
	Resource  int64  `json:"resource"`
	Threshold int64  `json:"threshold"`
	Severity  int64  `json:"severity"`
	Enable    bool   `json:"enable"`
}

func ruleID(typ int64, service string, resource, severity int64) string {
	return fmt.Sprintf("%d_%s_%d_%d", typ, service, resource, severity)
}

type ruleState struct {
	rules []*fakeRule
}

func init() {
	addSettingsGroup("SYNO.ResourceMonitor.Setting", map[string]any{"enable_history": false}, "enable_history")

	register(map[string]API{
		"SYNO.ResourceMonitor.Setting":   {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.ResourceMonitor.EventRule": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api, ok := strings.CutSuffix(key, "."+method)
		if !ok || !strings.HasPrefix(api, "SYNO.ResourceMonitor.") {
			return false
		}

		if api == "SYNO.ResourceMonitor.EventRule" {
			defer f.enterSerial(alarmRuleWrites, key, method != "list")()
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		if api == "SYNO.ResourceMonitor.Setting" {
			f.serveSettings(w, api, method, form)
			return true
		}

		f.eventRule(w, method, form)

		return true
	})
}

// alarmRuleWrites is the group of EventRule set and delete.
const alarmRuleWrites = "alarm rules"

// CheckSerialAlarmRuleWrites holds every alarm rule write a while and fails
// the test when another rule call arrives meanwhile, or a rule write arrives
// before the list that confirms the previous one: DSM keeps the rules as one
// list, and the provider holds one lock from the list before a rule write to
// the list that confirms it.
func (f *Fake) CheckSerialAlarmRuleWrites() {
	f.checkSerialWrites(alarmRuleWrites, &serialWrites{
		reads:    true,
		confirms: func(key string) bool { return key == "SYNO.ResourceMonitor.EventRule.list" },
	})
}

// rules returns the rule state. Callers hold f.mu.
func (f *Fake) rules() *ruleState {
	return familyState(f, "resourcemonitor", func() *ruleState { return &ruleState{} })
}

func (f *Fake) eventRule(w http.ResponseWriter, method string, form url.Values) {
	s := f.rules()

	switch method {
	case "list":
		items := make([]*fakeRule, 0, len(s.rules))
		items = append(items, s.rules...)
		replyOK(w, map[string]any{"rules": items, "support_internal": 0, "total": len(items)})
	case "set":
		typ, okType := jsonValue[int64](form, "type")
		service, okService := jsonValue[string](form, "service")
		resource, okResource := jsonValue[int64](form, "resource")
		threshold, okThreshold := jsonValue[int64](form, "threshold")
		severity, okSeverity := jsonValue[int64](form, "severity")
		enable, okEnable := jsonValue[bool](form, "enable")

		if !okType || !okService || !okResource || !okThreshold || !okSeverity || !okEnable {
			replyFail(w, 120)
			return
		}

		r := &fakeRule{
			ID: ruleID(typ, service, resource, severity), Type: typ, Service: service, Name: service,
			Resource: resource, Threshold: threshold, Severity: severity, Enable: enable,
		}

		old, hasID := jsonValue[string](form, "id")
		if hasID && !slices.ContainsFunc(s.rules, func(x *fakeRule) bool { return x.ID == old }) {
			replyFail(w, 120)
			return
		}

		if slices.ContainsFunc(s.rules, func(x *fakeRule) bool { return x.ID == r.ID && (!hasID || x.ID != old) }) {
			replyFail(w, codeRuleExists)
			return
		}

		if hasID {
			s.rules = slices.DeleteFunc(s.rules, func(x *fakeRule) bool { return x.ID == old })
		}

		s.rules = append(s.rules, r)
		replyOK(w, nil)
	case "delete":
		ids, ok := jsonValue[[]string](form, "id_list")
		if !ok {
			replyFail(w, 120)
			return
		}

		s.rules = slices.DeleteFunc(s.rules, func(x *fakeRule) bool { return slices.Contains(ids, x.ID) })
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// AlarmRules returns the ids of Resource Monitor's alarm rules.
func (f *Fake) AlarmRules() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	ids := []string{}
	for _, r := range f.rules().rules {
		ids = append(ids, r.ID)
	}

	return ids
}

// AddAlarmRule adds a system alarm rule, as one made in DSM, and returns its
// id.
func (f *Fake) AddAlarmRule(resource, threshold, severity int64, enable bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.rules()
	r := &fakeRule{
		ID: ruleID(0, "general", resource, severity), Type: 0, Service: "general", Name: "general",
		Resource: resource, Threshold: threshold, Severity: severity, Enable: enable,
	}
	s.rules = append(s.rules, r)

	return r.ID
}

// RemoveAlarmRule deletes a rule outside Terraform.
func (f *Fake) RemoveAlarmRule(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.rules()
	s.rules = slices.DeleteFunc(s.rules, func(x *fakeRule) bool { return x.ID == id })
}

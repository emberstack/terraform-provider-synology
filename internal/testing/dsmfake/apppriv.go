package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// Application privileges (SYNO.Core.AppPriv): a fixed set of applications,
// each with DSM's default "everyone" allow rule, and rules per principal that
// set merges by principal and application. Rules naming principals that no
// longer exist are not listed, as DSM drops them.

type appRule struct {
	Type    string   `json:"entity_type"`
	Name    string   `json:"entity_name"`
	AppID   string   `json:"app_id"`
	AllowIP []string `json:"allow_ip"`
	DenyIP  []string `json:"deny_ip"`
}

var fakeApps = []map[string]any{
	{"app_id": "SYNO.Desktop", "name": "DSM", "grant_by_default": true, "grant_type": []string{"local", "domain", "ldap"}, "isInternal": true, "service_type": "modules/LegacyApps", "supportIP": true},
	{"app_id": "SYNO.FTP", "name": "FTP", "grant_by_default": true, "grant_type": []string{"local", "domain", "ldap"}, "isInternal": true, "service_type": "modules/LegacyApps", "supportIP": true},
	{"app_id": "SYNO.SDS.App.FileStation3.Instance", "name": "File Station", "grant_by_default": true, "grant_type": []string{"local", "domain", "ldap"}, "isInternal": false, "service_type": "3rdparty/FileBrowser", "supportIP": true},
	{"app_id": "SYNO.Test.NoIP", "name": "No IP rules", "grant_by_default": true, "grant_type": []string{"local"}, "isInternal": false, "service_type": "3rdparty/Test", "supportIP": false},
	{"app_id": "SYNO.Test.DomainOnly", "name": "Domain only", "grant_by_default": true, "grant_type": []string{"domain"}, "isInternal": false, "service_type": "3rdparty/Test", "supportIP": true},
}

type appPrivState struct {
	rules []appRule
}

func init() {
	register(map[string]API{
		"SYNO.Core.AppPriv.App":  {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"},
		"SYNO.Core.AppPriv.Rule": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch {
		case key == "SYNO.Core.AppPriv.App.list":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.readHooks(key)
			replyOK(w, map[string]any{"applications": fakeApps, "total": len(fakeApps)})
		case strings.HasPrefix(key, "SYNO.Core.AppPriv.Rule."):
			f.mu.Lock()
			defer f.mu.Unlock()
			f.appRule(w, method, form)
		default:
			return false
		}

		return true
	})
}

func (f *Fake) appPriv() *appPrivState {
	return familyState(f, "apppriv", func() *appPrivState {
		s := &appPrivState{}
		for _, app := range fakeApps {
			s.rules = append(s.rules, appRule{Type: "everyone", Name: "everyone", AppID: app["app_id"].(string), AllowIP: []string{"0.0.0.0"}, DenyIP: []string{}})
		}

		return s
	})
}

// liveRule reports whether a rule's principal still exists. Callers hold
// f.mu.
func (f *Fake) liveRule(r appRule) bool {
	return r.Type == "everyone" || f.principalExists(r.Type, r.Name)
}

// appRule serves SYNO.Core.AppPriv.Rule list, set and delete. Callers hold
// f.mu.
func (f *Fake) appRule(w http.ResponseWriter, method string, form url.Values) {
	state := f.appPriv()

	switch method {
	case "list":
		f.readHooks("SYNO.Core.AppPriv.Rule.list")

		var app string
		if err := json.Unmarshal([]byte(form.Get("app_id")), &app); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.AppPriv.Rule.list app_id is not a JSON string")
			replyFail(w, 101)
			return
		}

		rules := []appRule{}
		for _, r := range state.rules {
			if r.AppID == app && f.liveRule(r) {
				rules = append(rules, r)
			}
		}

		replyOK(w, map[string]any{"rules": rules})
	case "set", "delete":
		var rules []appRule
		if err := json.Unmarshal([]byte(form.Get("rules")), &rules); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.AppPriv.Rule.%s rules is not a JSON array of rules", method)
			replyFail(w, 101)
			return
		}

		for _, r := range rules {
			if r.Type == "everyone" {
				f.t.Errorf("dsmfake: SYNO.Core.AppPriv.Rule.%s touches the everyone rule", method)
			}

			if method == "set" && !f.liveRule(r) {
				replyFail(w, 3400)
				return
			}
		}

		for _, r := range rules {
			kept := state.rules[:0]
			for _, have := range state.rules {
				if have.Type != r.Type || have.Name != r.Name || have.AppID != r.AppID {
					kept = append(kept, have)
				}
			}

			state.rules = kept

			if method == "set" {
				r.AllowIP, r.DenyIP = storedAddresses(r.AllowIP), storedAddresses(r.DenyIP)
				state.rules = append(state.rules, r)
			}
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// storedAddresses returns address entries as DSM stores them: IPv6 in lower
// case and shortened (host bits under a prefix kept), an IPv4-mapped IPv6
// address as IPv4, and IPv4 (with or without a mask) as sent.
func storedAddresses(entries []string) []string {
	out := []string{}

	for _, e := range entries {
		addr, bits, hasBits := strings.Cut(e, "/")

		a, err := netip.ParseAddr(addr)
		if err != nil || a.Is4() {
			out = append(out, e)
			continue
		}

		if a.Is4In6() && !hasBits {
			out = append(out, a.Unmap().String())
			continue
		}

		stored := a.String()
		if hasBits {
			stored += "/" + bits
		}

		out = append(out, stored)
	}

	return out
}

// SetAppRule stores a principal's rule for an application, as an
// administrator would in DSM.
func (f *Fake) SetAppRule(appID, typ, name string, allow, deny []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.storeAppRule(appID, typ, name, allow, deny)
}

// SetAppRuleOnRead stores a principal's rule right before the nth rules list
// from now answers.
func (f *Fake) SetAppRuleOnRead(nth int, appID, typ, name string, allow, deny []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.AppPriv.Rule.list", nth, func() { f.storeAppRule(appID, typ, name, allow, deny) })
}

// SetMembersOnAppListRead makes names the explicit members of group right
// before the nth application list from now answers. The provider reads that
// list only to check rules it is about to write, after every plan.
func (f *Fake) SetMembersOnAppListRead(nth int, group string, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.AppPriv.App.list", nth, func() { f.setMembers(group, names) })
}

// storeAppRule stores a principal's rule. Callers hold f.mu.
func (f *Fake) storeAppRule(appID, typ, name string, allow, deny []string) {
	state := f.appPriv()
	kept := state.rules[:0]
	for _, have := range state.rules {
		if have.Type != typ || have.Name != name || have.AppID != appID {
			kept = append(kept, have)
		}
	}

	state.rules = append(kept, appRule{Type: typ, Name: name, AppID: appID, AllowIP: append([]string{}, allow...), DenyIP: append([]string{}, deny...)})
}

// AppRule returns a principal's rule for an application as
// "allow=<list>;deny=<list>", or "" when it has none.
func (f *Fake) AppRule(appID, typ, name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, r := range f.appPriv().rules {
		if r.AppID == appID && r.Type == typ && r.Name == name && f.liveRule(r) {
			return "allow=" + strings.Join(r.AllowIP, ",") + ";deny=" + strings.Join(r.DenyIP, ",")
		}
	}

	return ""
}

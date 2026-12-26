package dsmfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// Login Portal (SYNO.Core.AppPortal*): reverse proxy rules, access control
// profiles, applications and the portal options, answered as DSM 7.4.1
// does. Rules keep their source host and port unique, compared
// case-sensitively, and their descriptions need not be; a null source host is
// every host, and a rule may name a profile that does not exist. Profiles keep
// their names unique and DSM answers 403 for every profile refusal; deletes of
// unknown UUIDs succeed, and DSM deletes a profile rules still refer to.
//
// Assumed, not recorded: 101 for an application DSM does not list, 4103 for an
// alias that is not a string, and an application without a default port. Of
// the source hosts DSM refuses (4152), only one with an underscore is modelled;
// 4155, 4156 and 4165 are not.

// Codes DSM answers SYNO.Core.AppPortal.ReverseProxy with.
const (
	codeRuleBadSource      = 4152
	codeRuleSourceTaken    = 4154
	codeRuleNotFound       = 4160
	codeRuleBadHeaderName  = 4164
	codeRuleDuplicateHead  = 4166
	codeRuleConnectTimeout = 4168
	codeRuleReadTimeout    = 4169
	codeRuleSendTimeout    = 4170
	codeProfileRefused     = 403
)

// fileStationApp is File Station's application id.
const fileStationApp = "SYNO.SDS.App.FileStation3.Instance"

var headerName = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_` + "`" + `|~-]+$`)

type appPortalState struct {
	rules    map[string]map[string]any
	profiles map[string]map[string]any
	// apps holds each application's object as get answers it, without
	// additional.
	apps     map[string]map[string]any
	defaults map[string]map[string]any
	options  map[string]any
	next     int
	// beforeRuleCreate runs before the next rule create is served.
	beforeRuleCreate func()
}

func init() {
	register(map[string]API{
		"SYNO.Core.AppPortal":               {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.AppPortal.AccessControl": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.AppPortal.Config":        {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.AppPortal.ReverseProxy":  {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if !strings.HasPrefix(api, "SYNO.Core.AppPortal") {
			return false
		}

		if key == "SYNO.Core.AppPortal.ReverseProxy.create" {
			f.runBeforeRuleCreate()
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		s := f.appPortal()

		switch api {
		case "SYNO.Core.AppPortal.ReverseProxy":
			f.reverseProxy(w, s, method, form)
		case "SYNO.Core.AppPortal.AccessControl":
			f.accessControl(w, s, method, form)
		case "SYNO.Core.AppPortal":
			f.portal(w, s, method, form)
		case "SYNO.Core.AppPortal.Config":
			f.portalConfig(w, s, method, form)
		default:
			return false
		}

		return true
	})
}

// appPortal returns the Login Portal state. Callers hold f.mu.
func (f *Fake) appPortal() *appPortalState {
	return familyState(f, "appportal", func() *appPortalState {
		return &appPortalState{
			rules:    map[string]map[string]any{},
			profiles: map[string]map[string]any{},
			apps: map[string]map[string]any{
				fileStationApp: {"id": fileStationApp, "display_name": "File Station", "enable_redirect": false},
			},
			defaults: map[string]map[string]any{
				fileStationApp: {"alias": "file", "fqdn": "file.example.com", "hsts": false, "http_port": 7000, "https_port": 7001},
			},
			options: map[string]any{"show_titlebar": true},
		}
	})
}

func (s *appPortalState) uuid() string {
	s.next++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", s.next)
}

// entry reads the entry parameter as a JSON object.
func entryParam(form url.Values) (map[string]any, bool) {
	e, ok := jsonValue[map[string]any](form, "entry")
	return e, ok && e != nil
}

func (f *Fake) reverseProxy(w http.ResponseWriter, s *appPortalState, method string, form url.Values) {
	switch method {
	case "list":
		items := make([]map[string]any, 0, len(s.rules))
		for _, id := range sortedKeys(s.rules) {
			items = append(items, s.rules[id])
		}

		replyOK(w, map[string]any{"entries": items})
	case "create", "update":
		e, ok := entryParam(form)
		if !ok {
			replyFail(w, 101)
			return
		}

		id, _ := e["UUID"].(string)
		if method == "update" && s.rules[id] == nil {
			replyFail(w, codeRuleNotFound)
			return
		}

		if code := f.checkRule(s, e, id); code != 0 {
			replyFail(w, code)
			return
		}

		if method == "create" {
			id = s.uuid()
		}

		stored := map[string]any{"UUID": id}
		for _, key := range []string{"backend", "customize_headers", "description", "frontend", "proxy_connect_timeout",
			"proxy_http_version", "proxy_intercept_errors", "proxy_read_timeout", "proxy_send_timeout"} {
			stored[key] = e[key]
		}

		if stored["customize_headers"] == nil {
			stored["customize_headers"] = []any{}
		}

		s.rules[id] = stored
		replyOK(w, nil)
	case "delete":
		ids, ok := jsonValue[[]string](form, "uuids")
		if !ok {
			replyFail(w, 101)
			return
		}

		for _, id := range ids {
			delete(s.rules, id)
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// checkRule returns the code DSM refuses e with, or 0. self is the rule an
// update changes.
func (f *Fake) checkRule(s *appPortalState, e map[string]any, self string) int {
	frontend, _ := e["frontend"].(map[string]any)
	if frontend == nil {
		return 101
	}

	if host, _ := frontend["fqdn"].(string); strings.Contains(host, "_") {
		return codeRuleBadSource
	}

	for id, r := range s.rules {
		other, _ := r["frontend"].(map[string]any)
		if id == self || fmt.Sprint(other["port"]) != fmt.Sprint(frontend["port"]) || other["fqdn"] != frontend["fqdn"] {
			continue
		}

		if frontend["fqdn"] == nil {
			// DSM refuses it (4155), but no test can record that: the write
			// guard refuses a rule for every host.
			f.t.Errorf("dsmfake: a second rule for every host on port %v", frontend["port"])
			return 101
		}

		return codeRuleSourceTaken
	}

	for code, key := range map[int]string{codeRuleConnectTimeout: "proxy_connect_timeout", codeRuleReadTimeout: "proxy_read_timeout", codeRuleSendTimeout: "proxy_send_timeout"} {
		if n, ok := e[key].(float64); !ok || n < 1 || n > 86400 {
			return code
		}
	}

	headers, _ := e["customize_headers"].([]any)
	seen := map[string]bool{}

	for _, item := range headers {
		h, _ := item.(map[string]any)
		name, _ := h["name"].(string)

		if !headerName.MatchString(name) {
			return codeRuleBadHeaderName
		}

		if seen[strings.ToLower(name)] {
			return codeRuleDuplicateHead
		}

		seen[strings.ToLower(name)] = true
	}

	return 0
}

func (f *Fake) accessControl(w http.ResponseWriter, s *appPortalState, method string, form url.Values) {
	switch method {
	case "list":
		items := make([]map[string]any, 0, len(s.profiles))
		for _, id := range sortedKeys(s.profiles) {
			items = append(items, s.profiles[id])
		}

		replyOK(w, map[string]any{"entries": items})
	case "create", "update":
		e, ok := entryParam(form)
		if !ok {
			replyFail(w, 101)
			return
		}

		id, _ := e["UUID"].(string)
		name, _ := e["name"].(string)

		if method == "update" && s.profiles[id] == nil {
			replyFail(w, codeProfileRefused)
			return
		}

		for other, p := range s.profiles {
			if other != id && p["name"] == name {
				replyFail(w, codeProfileRefused)
				return
			}
		}

		rules, _ := e["rules"].([]any)
		stored := make([]any, 0, len(rules))

		for _, item := range rules {
			r, _ := item.(map[string]any)
			address, _ := r["address"].(string)
			access, ok := r["access"].(bool)

			if !ok || !validAddress(address) {
				replyFail(w, codeProfileRefused)
				return
			}

			stored = append(stored, map[string]any{"access": access, "address": address})
		}

		if method == "create" {
			id = s.uuid()
		}

		s.profiles[id] = map[string]any{"UUID": id, "name": name, "rules": stored}
		replyOK(w, nil)
	case "delete":
		ids, ok := jsonValue[[]string](form, "uuids")
		if !ok {
			replyFail(w, 101)
			return
		}

		for _, id := range ids {
			delete(s.profiles, id)
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// validAddress reports what DSM accepts as a profile address: an IP
// address, a CIDR prefix, or "" for every address.
func validAddress(a string) bool {
	if a == "" {
		return true
	}

	if strings.Contains(a, "/") {
		_, err := netip.ParsePrefix(a)
		return err == nil
	}

	_, err := netip.ParseAddr(a)

	return err == nil
}

func (f *Fake) portalReply(s *appPortalState, id string, additional bool) map[string]any {
	reply := maps.Clone(s.apps[id])
	if additional {
		reply["additional"] = map[string]any{"default_setting": s.defaults[id]}
	}

	return reply
}

func wantsDefaults(form url.Values) bool {
	additional, _ := jsonValue[[]string](form, "additional")
	for _, a := range additional {
		if a == "default_setting" {
			return true
		}
	}

	return false
}

func (f *Fake) portal(w http.ResponseWriter, s *appPortalState, method string, form url.Values) {
	switch method {
	case "list":
		items := make([]map[string]any, 0, len(s.apps))
		for _, id := range sortedKeys(s.apps) {
			items = append(items, f.portalReply(s, id, wantsDefaults(form)))
		}

		replyOK(w, map[string]any{"portal": items})
	case "get":
		id, _ := jsonValue[string](form, "id")
		if s.apps[id] == nil {
			replyFail(w, 101)
			return
		}

		replyOK(w, f.portalReply(s, id, wantsDefaults(form)))
	case "set":
		id, _ := jsonValue[string](form, "id")
		app := s.apps[id]
		if app == nil {
			replyFail(w, 101)
			return
		}

		var alias any
		if raw := form.Get("alias"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &alias); err != nil {
				replyFail(w, 101)
				return
			}
		}

		switch a := alias.(type) {
		case nil:
			delete(app, "alias")
		case string:
			if a == "" {
				delete(app, "alias")
			} else {
				app["alias"] = a
			}
		default:
			replyFail(w, 4103)
			return
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

func (f *Fake) portalConfig(w http.ResponseWriter, s *appPortalState, method string, form url.Values) {
	switch method {
	case "get":
		replyOK(w, maps.Clone(s.options))
	case "set":
		v, ok := jsonValue[bool](form, "show_titlebar")
		if !ok {
			replyFail(w, 101)
			return
		}

		s.options["show_titlebar"] = v
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// ReverseProxyRules returns the reverse proxy rules as DSM lists them.
func (f *Fake) ReverseProxyRules() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.appPortal()
	out := make([]map[string]any, 0, len(s.rules))

	for _, id := range sortedKeys(s.rules) {
		out = append(out, maps.Clone(s.rules[id]))
	}

	return out
}

// SetReverseProxyRule stores rule as DSM would list it, as a change made in
// DSM: a new rule when it has no UUID, which it returns.
func (f *Fake) SetReverseProxyRule(rule map[string]any) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.appPortal()

	id, _ := rule["UUID"].(string)
	if id == "" {
		id = s.uuid()
	}

	stored := maps.Clone(rule)
	stored["UUID"] = id
	s.rules[id] = stored

	return id
}

// BeforeReverseProxyCreate runs fn before the next create of a reverse proxy
// rule is served. fn may use the Fake's methods; what it queues for a create,
// such as a failure, meets the one after.
func (f *Fake) BeforeReverseProxyCreate(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.appPortal().beforeRuleCreate = fn
}

// runBeforeRuleCreate runs what BeforeReverseProxyCreate queued. Callers do not
// hold f.mu.
func (f *Fake) runBeforeRuleCreate() {
	f.mu.Lock()
	s := f.appPortal()
	fn := s.beforeRuleCreate
	s.beforeRuleCreate = nil
	f.mu.Unlock()

	if fn != nil {
		fn()
	}
}

// RemoveReverseProxyRule deletes the rule uuid, as in DSM.
func (f *Fake) RemoveReverseProxyRule(uuid string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.appPortal().rules, uuid)
}

// AccessControlProfiles returns the access control profiles as DSM lists
// them.
func (f *Fake) AccessControlProfiles() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.appPortal()
	out := make([]map[string]any, 0, len(s.profiles))

	for _, id := range sortedKeys(s.profiles) {
		out = append(out, maps.Clone(s.profiles[id]))
	}

	return out
}

// SetAccessControlProfileRules replaces the rules of the profile uuid, as a
// change made in DSM: each rule is {address, access}, "" for every address.
func (f *Fake) SetAccessControlProfileRules(uuid string, rules []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	list := make([]any, 0, len(rules))
	for _, r := range rules {
		list = append(list, maps.Clone(r))
	}

	f.appPortal().profiles[uuid]["rules"] = list
}

// RemoveAccessControlProfile deletes the profile uuid, as in DSM.
func (f *Fake) RemoveAccessControlProfile(uuid string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.appPortal().profiles, uuid)
}

// SetApplication adds an application with a login portal and no alias, or
// replaces it, as when its package is installed; defaultAlias is the alias DSM
// suggests for it.
func (f *Fake) SetApplication(id, displayName, defaultAlias string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.appPortal()
	s.apps[id] = map[string]any{"id": id, "display_name": displayName, "enable_redirect": false}
	s.defaults[id] = map[string]any{"alias": defaultAlias, "fqdn": defaultAlias + ".example.com", "hsts": false, "http_port": 7002, "https_port": 7003}
}

// RemoveApplication removes application id, as when its package is removed.
func (f *Fake) RemoveApplication(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.appPortal()
	delete(s.apps, id)
	delete(s.defaults, id)
}

// SetAppDefaultPorts sets the ports DSM suggests for application id; 0 leaves
// one out of DSM's replies.
func (f *Fake) SetAppDefaultPorts(id string, httpPort, httpsPort int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	defaults := f.appPortal().defaults[id]
	for key, port := range map[string]int{"http_port": httpPort, "https_port": httpsPort} {
		if port == 0 {
			delete(defaults, key)
		} else {
			defaults[key] = port
		}
	}
}

// AppAlias returns the alias of application id, or "".
func (f *Fake) AppAlias(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	a, _ := f.appPortal().apps[id]["alias"].(string)

	return a
}

// SetAppAlias sets the alias of application id, "" to clear it, as in DSM.
func (f *Fake) SetAppAlias(id, alias string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	app := f.appPortal().apps[id]
	if alias == "" {
		delete(app, "alias")
	} else {
		app["alias"] = alias
	}
}

// SetAppProfile makes application id use the access control profile uuid, "" for
// none, as in DSM.
func (f *Fake) SetAppProfile(id, uuid string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	app := f.appPortal().apps[id]
	if uuid == "" {
		delete(app, "acl")
	} else {
		app["acl"] = uuid
	}
}

// PortalTitleBar returns the login portal's show_titlebar option.
func (f *Fake) PortalTitleBar() bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	v, _ := f.appPortal().options["show_titlebar"].(bool)

	return v
}

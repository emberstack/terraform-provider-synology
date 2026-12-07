package dsmfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// The Security panel, the firewall's lookups and Security Advisor
// (SYNO.Core.Security.*, SYNO.Core.SmartBlock, SYNO.Core.Service*,
// SYNO.Core.SecurityScan.Conf,
// SYNO.SecurityAdvisor.Conf*), as DSM 7.4.1 answers them. Setting groups are
// maps keyed by the API's own keys, which tests read and change with
// SecuritySetting and SetSecuritySetting; SNMP and Terminal (snmp.go,
// terminal.go) keep theirs the same way.

const (
	secAPIFirewall        = "SYNO.Core.Security.Firewall"
	secAPIFirewallConf    = "SYNO.Core.Security.Firewall.Conf"
	secAPIFirewallProfile = "SYNO.Core.Security.Firewall.Profile"
	secAPIFirewallAdapter = "SYNO.Core.Security.Firewall.Adapter"
	secAPIGeoip           = "SYNO.Core.Security.Firewall.Geoip"
	secAPIService         = "SYNO.Core.Service"
	secAPIPortInfo        = "SYNO.Core.Service.PortInfo"
	secAPIAutoBlock       = "SYNO.Core.Security.AutoBlock"
	secAPIAutoBlockRules  = "SYNO.Core.Security.AutoBlock.Rules"
	secAPISmartBlock      = "SYNO.Core.SmartBlock"
	secAPIDoS             = "SYNO.Core.Security.DoS"
	secAPIScanConf        = "SYNO.Core.SecurityScan.Conf"
	secAPIAdvisorConf     = "SYNO.SecurityAdvisor.Conf"
	secAPIChecklist       = "SYNO.SecurityAdvisor.Conf.Checklist"
	secAPIChecklistAlert  = "SYNO.SecurityAdvisor.Conf.Checklist.Alert"
	secAPIConnection      = "SYNO.Core.CurrentConnection"
)

// secEntry is one Auto Block list entry.
type secEntry struct {
	ip      string
	created int64
	expires int64
}

type securityState struct {
	// groups are the setting groups by API, as get answers them.
	groups   map[string]map[string]any
	profiles map[string]map[string]any
	adapters []string
	// dos holds DoS protection for each network interface DSM has.
	dos       map[string]bool
	countries []string
	services  []map[string]any
	ports     []map[string]any
	lists     map[string][]secEntry
	// checklists are the check lists by baseline; alerts the thresholds of
	// real-time checks, by analyzer/label, which every baseline shares.
	checklists map[string][]map[string]any
	alerts     map[string]map[string]any
	clock      int64
	// churn is how many more list reads of a later page drop the list's
	// first entry first.
	churn int
	// sessionFrom is where the connection list shows the signed-in
	// account's web sessions come from; "" lists none.
	sessionFrom string
}

func init() {
	entry := API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"}
	apis := map[string]API{}

	for _, name := range []string{
		secAPIFirewall, secAPIFirewallConf, secAPIFirewallProfile, secAPIFirewallAdapter, secAPIGeoip, secAPIPortInfo,
		secAPIAutoBlock, secAPIAutoBlockRules, secAPISmartBlock, secAPIScanConf, secAPIAdvisorConf,
		secAPIChecklist, secAPIChecklistAlert, secAPIConnection,
	} {
		apis[name] = entry
	}

	apis[secAPIService] = API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"}
	apis[secAPIDoS] = API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"}

	register(apis, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if _, ok := apis[api]; !ok {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		f.securityServe(w, api, method, form)

		return true
	})
}

// security returns the family's state. Callers hold f.mu.
func (f *Fake) security() *securityState {
	return familyState(f, "security", func() *securityState {
		return &securityState{
			groups: map[string]map[string]any{
				secAPIFirewall:     {"enable_firewall": false, "profile_name": "default"},
				secAPIFirewallConf: {"enable_port_check": true},
				secAPIAutoBlock:    {"enable": false, "attempts": 10, "within_mins": 5, "expire_day": 0},
				secAPISmartBlock: {
					"enabled": false, "untrust_try": 5, "untrust_minute": 1, "untrust_lock": 30,
					"trust_try": 10, "trust_minute": 1, "trust_lock": 30,
				},
				secAPIScanConf: {
					"defaultGroup": "custom", "enableSchedule": true, "weekday": "6", "hour": 5, "minute": 48,
					"scheduleTaskId": 2, "success": true,
				},
				secAPIAdvisorConf: {"enable_daily_report": false, "enable_monthly_report": false, "location": "", "location_exists": false},
				snmpAPI: {
					"enable_snmp": false, "enable_snmp_v1v2": false, "enable_snmp_v3": false, "rocommunity": "", "rouser": "",
					"name": "", "node0_name": "", "node1_name": "", "location": "", "contact": "",
				},
				termAPI: termDefaults(),
			},
			profiles: map[string]map[string]any{
				"default": {"global": map[string]any{"policy": "none", "rules": []any{}}},
				"custom":  {"global": map[string]any{"policy": "none", "rules": []any{}}},
			},
			adapters:  []string{"eth0", "global", "pppoe", "vpn", "wlan0"},
			dos:       map[string]bool{"eth0": false, "pppoe": false},
			countries: []string{"US", "DE", "RO", "IS", "JP"},
			services: []map[string]any{
				{"service_id": "chronyd", "display_name_section_key": "helptoc:ntp_service", "enable_status": "enabled", "additional": map[string]any{"active_status": "active"}},
				{"service_id": "ftp-pure", "display_name_section_key": "tree:leaf_ftp", "enable_status": "disabled", "additional": map[string]any{"active_status": "inactive"}},
				{"service_id": "snmpd", "display_name_section_key": "SNMP", "enable_status": "static", "additional": map[string]any{"active_status": "inactive"}},
			},
			ports: []map[string]any{
				{"port_id": "ntp", "name": "NTP", "desc": "NTP Service", "protocol": "udp", "dst_port": []any{"123"}, "src_port": nil},
				{"port_id": "ftp", "name": "FTP", "desc": "FTP Server", "protocol": "tcp", "dst_port": []any{"21", "55536-55899"}, "src_port": nil},
				{"port_id": "cifs", "name": "CIFS", "desc": "Windows file server", "protocol": "all", "dst_port": []any{"137", "138", "139", "445"}, "src_port": []any{"137", "138"}},
			},
			lists: map[string][]secEntry{"allow": nil, "deny": nil},
			checklists: map[string][]map[string]any{
				"custom":  secChecklist(false),
				"home":    secChecklist(true),
				"company": secChecklist(true),
			},
			alerts:      map[string]map[string]any{"brute_force_attack/BruteForceAttack": {"thresh_fails": 10, "thresh_minutes": 5}},
			clock:       1767225600,
			sessionFrom: "127.0.0.1",
		}
	})
}

// secChecklist is a baseline's check list as DSM 7.4.1 lists it, abnormal
// login twice included.
func secChecklist(bruteForce bool) []map[string]any {
	abnormal := map[string]any{
		"analyzer": "abnormal_login", "category": "userInfo", "enable": true, "is_learning": true, "label": "AbnormalLogin",
		"remain_days": 14, "remain_hours": 0, "severity": "high", "str_id": "abnormal_login", "str_section": "loganalyzer",
	}

	return []map[string]any{abnormal, maps.Clone(abnormal), {
		"analyzer": "brute_force_attack", "category": "userInfo", "enable": bruteForce, "label": "BruteForceAttack",
		"severity": "medium", "str_id": "brute_force_attack", "str_section": "loganalyzer",
	}}
}

// SecuritySetting returns key of the setting group of api, such as
// SYNO.Core.Security.AutoBlock, SYNO.Core.SmartBlock, SYNO.Core.SNMP or
// SYNO.Core.Terminal, as get answers it: numbers as float64 once a set
// wrote them.
func (f *Fake) SecuritySetting(api, key string) any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.security().groups[api][key]
}

// SetSecuritySetting changes key of the setting group of api, as a change in
// DSM would.
func (f *Fake) SetSecuritySetting(api, key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.security().groups[api][key] = v
}

// DoSProtection reports whether DoS protection is on for adapter.
func (f *Fake) DoSProtection(adapter string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.security().dos[adapter]
}

// SetDoSProtection turns DoS protection on or off for adapter, as in DSM.
func (f *Fake) SetDoSProtection(adapter string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.security().dos[adapter] = on
}

// AddAutoBlockEntry puts ip on an Auto Block list ("allow" or "deny"), as in
// DSM.
func (f *Fake) AddAutoBlockEntry(list, ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.security()
	s.clock++
	s.lists[list] = append(s.lists[list], secEntry{ip: ip, created: s.clock})
}

// RemoveAutoBlockEntry takes ip off an Auto Block list, as in DSM.
func (f *Fake) RemoveAutoBlockEntry(list, ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.security()
	s.lists[list] = slices.DeleteFunc(s.lists[list], func(e secEntry) bool { return e.ip == ip })
}

// AutoBlockEntries returns the addresses on an Auto Block list.
func (f *Fake) AutoBlockEntries(list string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []string
	for _, e := range f.security().lists[list] {
		out = append(out, e.ip)
	}

	return out
}

// ChurnAutoBlockLists makes the next reads of a later page of an Auto Block
// list drop its first entry first, times times, as when a block expires
// while the list is read and every later entry moves up a place.
func (f *Fake) ChurnAutoBlockLists(times int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.security().churn = times
}

// SetSessionAddress sets where DSM's connection list shows the signed-in
// account's web sessions come from (127.0.0.1 unless set); "" lists none.
func (f *Fake) SetSessionAddress(from string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.security().sessionFrom = from
}

// secConnections answers the current connections: the signed-in account's
// web sessions from one address, and another account's from elsewhere.
func (f *Fake) secConnections(w http.ResponseWriter, s *securityState, form url.Values) {
	if form.Get("offset") != "0" || form.Get("limit") != "-1" {
		f.t.Errorf("dsmfake: CurrentConnection get with offset %q and limit %q; the provider reads every entry", form.Get("offset"), form.Get("limit"))
	}

	entry := func(who, from string) map[string]any {
		return map[string]any{
			"can_be_kicked": true, "descr": "DiskStation Manager", "did": "fakedid", "first_login_time": "2026/01/01 00:00:00",
			"from": from, "is_amfa": false, "is_current_connected": false, "is_otp_trusted": false, "location": "",
			"pid": 1, "protocol": "HTTP/HTTPS", "time": "2026/01/01 00:00:00", "type": "HTTP/HTTPS", "user_agent": "",
			"user_can_be_disabled": true, "who": who,
		}
	}

	items := []map[string]any{entry("admin", "192.0.2.99")}
	if s.sessionFrom != "" {
		items = append(items, entry(f.Username, s.sessionFrom))
	}

	replyOK(w, map[string]any{"items": items, "systime": "Thu Jan  1 00:00:00 2026\n", "total": len(items)})
}

// SetFirewallProfile adds or replaces a firewall profile: its adapters, each
// {policy, rules}.
func (f *Fake) SetFirewallProfile(name string, adapters map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.security().profiles[name] = adapters
}

// AlertThreshold returns a threshold of a real-time Security Advisor check.
func (f *Fake) AlertThreshold(analyzer, label, key string) any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.security().alerts[analyzer+"/"+label][key]
}

// SetAlertThreshold changes a threshold of a real-time check, as in DSM.
func (f *Fake) SetAlertThreshold(analyzer, label, key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.security().alerts[analyzer+"/"+label][key] = v
}

// secParams decodes every parameter of a JSON-format request. Callers check
// the result.
func secParams(form url.Values) (map[string]any, bool) {
	out := map[string]any{}

	for key, values := range form {
		switch key {
		case "api", "version", "method", "_sid":
			continue
		}

		var v any
		if len(values) == 0 || json.Unmarshal([]byte(values[0]), &v) != nil {
			return nil, false
		}

		out[key] = v
	}

	return out, true
}

// secTyped reports whether every value of p has the JSON type of the same
// key in group: a set takes only keys get answers, with the same types.
func secTyped(p, group map[string]any) bool {
	for key, v := range p {
		have, ok := group[key]
		if !ok || fmt.Sprintf("%T", secNormal(v)) != fmt.Sprintf("%T", secNormal(have)) {
			return false
		}
	}

	return true
}

// secNormal makes numbers float64, as JSON decodes them.
func secNormal(v any) any {
	switch n := v.(type) {
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}

	return v
}

// securityServe answers the family's methods. Callers hold f.mu.
func (f *Fake) securityServe(w http.ResponseWriter, api, method string, form url.Values) {
	s := f.security()

	p, ok := secParams(form)
	if !ok {
		replyFail(w, 101)
		return
	}

	switch api + "." + method {
	case secAPIFirewall + ".get", secAPIFirewallConf + ".get", secAPIAutoBlock + ".get", secAPISmartBlock + ".get", secAPIScanConf + ".get", secAPIAdvisorConf + ".get":
		replyOK(w, maps.Clone(s.groups[api]))
	case secAPIAutoBlock + ".set":
		f.secAutoBlockSet(w, s, p)
	case secAPISmartBlock + ".set":
		if len(p) == 0 || !secTyped(p, s.groups[api]) {
			replyFail(w, 120)
			return
		}

		maps.Copy(s.groups[api], p)
		replyOK(w, nil)
	case secAPIFirewallProfile + ".list":
		replyOK(w, map[string]any{"profile_names": slices.Sorted(maps.Keys(s.profiles))})
	case secAPIFirewallProfile + ".get":
		name, _ := p["name"].(string)

		profile, ok := s.profiles[name]
		if !ok {
			replyFail(w, 117)
			return
		}

		reply := map[string]any{"name": name}
		maps.Copy(reply, profile)
		replyOK(w, reply)
	case secAPIFirewallAdapter + ".list":
		replyOK(w, map[string]any{"adapter_names": slices.Clone(s.adapters)})
	case secAPIGeoip + ".list":
		countries := make([]map[string]any, 0, len(s.countries))
		for _, code := range s.countries {
			countries = append(countries, map[string]any{"country_code": code})
		}

		replyOK(w, map[string]any{"countries": countries})
	case secAPIService + ".get":
		if form.Get("version") != "3" {
			replyFail(w, 104)
			return
		}

		services := make([]map[string]any, 0, len(s.services))
		for _, svc := range s.services {
			item := maps.Clone(svc)
			if _, ok := p["additional"]; !ok {
				delete(item, "additional")
			}

			services = append(services, item)
		}

		replyOK(w, map[string]any{"service": services})
	case secAPIPortInfo + ".load":
		replyOK(w, map[string]any{"port_info": slices.Clone(s.ports)})
	case secAPIDoS + ".get", secAPIDoS + ".set":
		f.secDoS(w, s, method, form, p)
	case secAPIAutoBlockRules + ".list", secAPIAutoBlockRules + ".get", secAPIAutoBlockRules + ".create", secAPIAutoBlockRules + ".delete":
		f.secRules(w, s, method, p)
	case secAPIConnection + ".get":
		f.secConnections(w, s, form)
	case secAPIScanConf + ".set":
		f.secScanSet(w, s, p)
	case secAPIAdvisorConf + ".set":
		f.secAdvisorSet(w, s, p)
	case secAPIChecklist + ".list":
		group, _ := p["group"].(string)

		items, ok := s.checklists[group]
		if !ok {
			// DSM answers a group that is no baseline too.
			items = nil
		}

		out := make([]map[string]any, 0, len(items))
		for _, item := range items {
			item = maps.Clone(item)
			if config, ok := s.alerts[item["analyzer"].(string)+"/"+item["label"].(string)]; ok {
				item["config"] = maps.Clone(config)
			}

			out = append(out, item)
		}

		replyOK(w, map[string]any{"items": out})
	case secAPIChecklistAlert + ".set":
		analyzer, _ := p["analyzer"].(string)
		label, _ := p["label"].(string)
		config, _ := p["config"].(map[string]any)

		have, ok := s.alerts[analyzer+"/"+label]
		if !ok || config == nil || !secTyped(config, have) {
			replyFail(w, 120)
			return
		}

		maps.Copy(have, config)
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// secAutoBlockSet stores enable, attempts and within_mins, and expire_day
// from enable_expire and expire_day; DSM wants the first four in every set.
func (f *Fake) secAutoBlockSet(w http.ResponseWriter, s *securityState, p map[string]any) {
	group := s.groups[secAPIAutoBlock]

	expire, hasExpire := p["enable_expire"].(bool)
	delete(p, "enable_expire")

	days, hasDays := p["expire_day"]
	delete(p, "expire_day")

	for _, key := range []string{"enable", "attempts", "within_mins"} {
		if _, ok := p[key]; !ok || !hasExpire {
			replyFail(w, 5100)
			return
		}
	}

	if !secTyped(p, group) || expire && !hasDays {
		replyFail(w, 120)
		return
	}

	// Off, DSM ignores the rest and shows its defaults.
	if p["enable"] == false {
		group["enable"], group["attempts"], group["within_mins"], group["expire_day"] = false, 10, 5, 0
		replyOK(w, nil)

		return
	}

	maps.Copy(group, p)

	group["expire_day"] = 0
	if expire {
		group["expire_day"] = days
	}

	replyOK(w, nil)
}

// secDoS answers DoS get and set, version 2 only, for the interfaces DSM has.
func (f *Fake) secDoS(w http.ResponseWriter, s *securityState, method string, form url.Values, p map[string]any) {
	if form.Get("version") != "2" {
		replyFail(w, 114)
		return
	}

	configs, ok := p["configs"].([]any)
	if !ok {
		replyFail(w, 114)
		return
	}

	type config struct {
		adapter string
		on      *bool
	}

	parsed := make([]config, 0, len(configs))

	for _, raw := range configs {
		item, _ := raw.(map[string]any)
		name, _ := item["adapter"].(string)

		if _, known := s.dos[name]; !known {
			replyFail(w, 114)
			return
		}

		c := config{adapter: name}
		if on, ok := item["dos_protect_enable"].(bool); ok {
			c.on = &on
		} else if method == "set" {
			replyFail(w, 114)
			return
		}

		parsed = append(parsed, c)
	}

	if method == "set" {
		for _, c := range parsed {
			s.dos[c.adapter] = *c.on
		}

		replyOK(w, nil)

		return
	}

	out := make([]map[string]any, 0, len(parsed))
	for _, c := range parsed {
		out = append(out, map[string]any{"adapter": c.adapter, "dos_protect_enable": s.dos[c.adapter]})
	}

	replyOK(w, out)
}

// secRules answers the Auto Block lists.
func (f *Fake) secRules(w http.ResponseWriter, s *securityState, method string, p map[string]any) {
	list, _ := p["type"].(string)

	switch method {
	case "get":
		ip, _ := p["ip"].(string)

		for _, name := range []string{"allow", "deny"} {
			if slices.ContainsFunc(s.lists[name], func(e secEntry) bool { return e.ip == ip }) {
				replyOK(w, map[string]any{"type": name})
				return
			}
		}

		replyOK(w, map[string]any{"type": "NA"})

		return
	case "list":
		entries, ok := s.lists[list]
		offset, okOffset := p["offset"].(float64)
		limit, okLimit := p["limit"].(float64)

		if !ok || !okOffset || !okLimit || offset < 0 || limit < 1 {
			replyFail(w, 120)
			return
		}

		if offset > 0 && s.churn > 0 && len(entries) > 0 {
			s.churn--
			entries = slices.Delete(slices.Clone(entries), 0, 1)
			s.lists[list] = entries
		}

		items := []map[string]any{}
		for i := int(offset); i < len(entries) && i < int(offset+limit); i++ {
			e := entries[i]
			items = append(items, map[string]any{"ip": e.ip, "record_date": e.created, "expire_date": e.expires, "is_public_ip": false, "country": ""})
		}

		replyOK(w, map[string]any{"ip_info": items, "offset": int(offset), "total": len(entries)})

		return
	}

	if _, ok := s.lists[list]; !ok {
		replyFail(w, 120)
		return
	}

	raw, _ := p["ip"].([]any)
	if len(raw) == 0 {
		replyFail(w, 120)
		return
	}

	ips := make([]string, 0, len(raw))

	for _, v := range raw {
		ip, _ := v.(string)
		if !secValidAddress(ip) {
			replyFail(w, 120)
			return
		}

		ips = append(ips, ip)
	}

	if method == "delete" {
		for _, ip := range ips {
			if !slices.ContainsFunc(s.lists[list], func(e secEntry) bool { return e.ip == ip }) {
				replyFail(w, 5106)
				return
			}
		}

		s.lists[list] = slices.DeleteFunc(s.lists[list], func(e secEntry) bool { return slices.Contains(ips, e.ip) })
		replyOK(w, nil)

		return
	}

	days, _ := p["block_days"].(float64)
	overwrite, _ := p["overwrite"].(bool)

	for _, ip := range ips {
		other := "allow"
		if list == "allow" {
			other = "deny"
		}

		if slices.ContainsFunc(s.lists[other], func(e secEntry) bool { return e.ip == ip }) {
			if !overwrite {
				continue
			}

			s.lists[other] = slices.DeleteFunc(s.lists[other], func(e secEntry) bool { return e.ip == ip })
		}

		if slices.ContainsFunc(s.lists[list], func(e secEntry) bool { return e.ip == ip }) {
			continue
		}

		s.clock++

		e := secEntry{ip: ip, created: s.clock}
		if list == "deny" && days > 0 {
			e.expires = s.clock + int64(days)*86400
		}

		s.lists[list] = append(s.lists[list], e)
	}

	replyOK(w, nil)
}

// secValidAddress reports whether ip is an address or a CIDR subnet.
func secValidAddress(ip string) bool {
	if _, err := netip.ParseAddr(ip); err == nil {
		return true
	}

	_, err := netip.ParsePrefix(ip)

	return err == nil
}

// secScanSet stores Input's argGroup and schedule; the schedule must carry
// the task id get answers.
func (f *Fake) secScanSet(w http.ResponseWriter, s *securityState, p map[string]any) {
	input, ok := p["Input"].(map[string]any)
	if !ok || len(input) == 0 {
		replyFail(w, 120)
		return
	}

	group := s.groups[secAPIScanConf]

	if baseline, ok := input["argGroup"]; ok {
		name, _ := baseline.(string)
		if _, known := s.checklists[name]; !known {
			replyFail(w, 120)
			return
		}

		group["defaultGroup"] = name
		delete(input, "argGroup")
	}

	if len(input) > 0 {
		for _, key := range []string{"enableSchedule", "weekday", "hour", "minute", "scheduleTaskId"} {
			if _, ok := input[key]; !ok {
				replyFail(w, 120)
				return
			}
		}

		if !secTyped(input, group) || secNormal(input["scheduleTaskId"]) != secNormal(group["scheduleTaskId"]) {
			replyFail(w, 120)
			return
		}

		maps.Copy(group, input)
	}

	replyOK(w, nil)
}

// secAdvisorSet stores the report settings and the baseline (group).
func (f *Fake) secAdvisorSet(w http.ResponseWriter, s *securityState, p map[string]any) {
	group := s.groups[secAPIAdvisorConf]

	if baseline, ok := p["group"]; ok {
		name, _ := baseline.(string)
		if _, known := s.checklists[name]; !known {
			replyFail(w, 120)
			return
		}

		delete(p, "group")
	}

	if !secTyped(p, group) {
		replyFail(w, 120)
		return
	}

	maps.Copy(group, p)

	if location, ok := p["location"].(string); ok {
		group["location_exists"] = location != ""
	}

	replyOK(w, nil)
}

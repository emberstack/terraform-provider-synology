// Package security is DSM's Security panel and Security Advisor: the
// firewall's state and profiles (read only), the service and port lookups
// the firewall uses, Auto Block and its allow and block lists, Account
// Protection (SYNO.Core.SmartBlock), DoS protection, and Security Advisor's
// schedule, reports and real-time alert thresholds.
package security

import "github.com/emberstack/terraform-provider-synology/internal/client"

// The APIs.
const (
	apiFirewall        = "SYNO.Core.Security.Firewall"
	apiFirewallConf    = "SYNO.Core.Security.Firewall.Conf"
	apiFirewallProfile = "SYNO.Core.Security.Firewall.Profile"
	apiFirewallAdapter = "SYNO.Core.Security.Firewall.Adapter"
	apiGeoip           = "SYNO.Core.Security.Firewall.Geoip"
	apiService         = "SYNO.Core.Service"
	apiPortInfo        = "SYNO.Core.Service.PortInfo"
	apiAutoBlock       = "SYNO.Core.Security.AutoBlock"
	apiAutoBlockRules  = "SYNO.Core.Security.AutoBlock.Rules"
	apiSmartBlock      = "SYNO.Core.SmartBlock"
	apiDoS             = "SYNO.Core.Security.DoS"
	apiScanConf        = "SYNO.Core.SecurityScan.Conf"
	apiAdvisorConf     = "SYNO.SecurityAdvisor.Conf"
	apiChecklist       = "SYNO.SecurityAdvisor.Conf.Checklist"
	apiChecklistAlert  = "SYNO.SecurityAdvisor.Conf.Checklist.Alert"
	apiConnection      = "SYNO.Core.CurrentConnection"
)

// Codes DSM answers on these APIs.
const (
	// CodeBadParameter answers a DoS get or set naming an adapter DSM does
	// not have, and a Checklist list without its group.
	CodeBadParameter = 114
	// CodeProfileMissing answers Firewall.Profile get for a profile that does
	// not exist. It is DSM's shared "busy" code, which the client may retry,
	// so absence is decided from Profile list instead.
	CodeProfileMissing = 117
	// CodeAutoBlockIncomplete answered an Auto Block set of attempts alone;
	// the family always sends enable, attempts, within_mins and
	// enable_expire together.
	CodeAutoBlockIncomplete = 5100
	// CodeNotListed answers a Rules delete of an address the list does not
	// hold.
	CodeNotListed = 5106
)

func read(api, name string, version int) client.Method {
	return client.Method{API: api, Name: name, Versions: []int{version}, Format: client.FormatJSON, Kind: client.KindRead}
}

func settingsWrite(api, name string, version int, codes map[int]string, checks ...client.Check) client.Method {
	return client.Method{
		API: api, Name: name, Versions: []int{version}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
		Codes: codes, Checks: checks,
	}
}

// addressChecks admit an Auto Block list write only for addresses in a
// documentation range while the write guard is on.
var addressChecks = []client.Check{{Param: "ip", At: "[]", Is: client.IsDocAddress}}

// The firewall and lookup methods, all reads. Firewall get answers
// {enable_firewall, profile_name}; Firewall.Conf get {enable_port_check};
// Profile list {profile_names}; Profile get {name, <adapter>: {policy,
// rules}}, where adapter is global, an interface name or vpn, and an unknown
// name answers CodeProfileMissing; Adapter list {adapter_names}; Geoip list
// {countries: [{country_code}]}. Service get (version 3) with additional
// ["active_status"] answers {service: [{service_id, display_name_section_key,
// enable_status, additional: {active_status}}]}, and PortInfo load {port_info:
// [{port_id, name, desc, protocol, dst_port, src_port}]}, the port lists as
// strings ("873", "3240-3259") or null.
var (
	MethodFirewallGet     = read(apiFirewall, "get", 1)
	MethodFirewallConfGet = read(apiFirewallConf, "get", 1)
	MethodProfileList     = read(apiFirewallProfile, "list", 1)
	MethodProfileGet      = read(apiFirewallProfile, "get", 1)
	MethodAdapterList     = read(apiFirewallAdapter, "list", 1)
	MethodGeoipList       = read(apiGeoip, "list", 1)
	MethodServiceGet      = read(apiService, "get", 3)
	MethodPortInfoLoad    = read(apiPortInfo, "load", 1)
)

// The Auto Block methods. get answers {enable, attempts, within_mins,
// expire_day}, expire_day 0 meaning blocks never expire; set carries enable,
// attempts, within_mins and enable_expire, and expire_day when enable_expire
// is true (a set of attempts alone answers CodeAutoBlockIncomplete). While
// Auto Block is off, set ignores everything but enable, and get shows DSM's
// defaults: 10 attempts, 5 minutes, no expiry. Rules list takes {type:
// "allow"|"deny", offset, limit} and answers {ip_info: [{ip, record_date,
// expire_date, is_public_ip, country}], offset, total}, total counting the
// whole list; the dates are epoch seconds and expire_date 0 means never.
// Rules get {ip} answers {type}: "allow", "deny" or "NA" when neither list
// holds the address. Rules create takes {type, ip: [...], block_days,
// overwrite}; with overwrite false an address already listed stays where it
// is, and DSM answers success. Rules delete takes {type, ip: [...]} and
// answers CodeNotListed for an address the list does not hold.
var (
	MethodAutoBlockGet = read(apiAutoBlock, "get", 1)
	MethodAutoBlockSet = settingsWrite(apiAutoBlock, "set", 1, map[int]string{
		CodeAutoBlockIncomplete: "DSM wants every Auto Block setting in one write",
	})

	MethodRulesList   = read(apiAutoBlockRules, "list", 1)
	MethodRulesGet    = read(apiAutoBlockRules, "get", 1)
	MethodRulesCreate = client.Method{
		API: apiAutoBlockRules, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Checks: addressChecks,
	}
	MethodRulesDelete = client.Method{
		API: apiAutoBlockRules, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Checks: addressChecks,
		Codes: map[int]string{CodeNotListed: "the list does not hold the address"},
	}
)

// The current connections, which an Auto Block entry checks the provider's
// own address against. get takes {offset, limit}, limit -1 for every entry,
// and answers {items: [{who, from, protocol, type, descr, did, pid, time,
// first_login_time, location, user_agent, can_be_kicked, is_current_connected,
// ...}], total, systime}: one entry per account and address, from the
// address for a web session (protocol "HTTP/HTTPS").
var MethodConnectionsGet = read(apiConnection, "get", 1)

// Account Protection: get answers {enabled, untrust_try, untrust_minute,
// untrust_lock, trust_try, trust_minute, trust_lock}; set takes the same
// keys and keeps a key left out.
var (
	MethodSmartBlockGet = read(apiSmartBlock, "get", 1)
	MethodSmartBlockSet = settingsWrite(apiSmartBlock, "set", 1, nil)
)

// DoS protection, at version 2: get takes {configs: [{adapter}]} and answers
// [{adapter, dos_protect_enable}]; set takes {configs: [{adapter,
// dos_protect_enable}]}. Both answer CodeBadParameter for an adapter DSM does
// not have, and get without configs too.
var (
	MethodDoSGet = client.Method{
		API: apiDoS, Name: "get", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{CodeBadParameter: "an adapter DSM does not have"},
	}
	MethodDoSSet = settingsWrite(apiDoS, "set", 2, map[int]string{CodeBadParameter: "an adapter DSM does not have"})
)

// Security Advisor. SecurityScan.Conf get answers {defaultGroup,
// enableSchedule, weekday, hour, minute, scheduleTaskId}; set takes {Input:
// {...}} with argGroup and the schedule keys, which travel together with the
// scheduleTaskId get answered (the schedule is a Task Scheduler task DSM
// owns). SecurityAdvisor.Conf get answers {group?, location, location_exists,
// enable_daily_report, enable_monthly_report}; set takes any of {group,
// location, enable_daily_report, enable_monthly_report}. Checklist list takes
// {group} and answers {items: [{analyzer, label, enable, config?, ...}]}, also
// for a group that is not a baseline;
// Checklist.Alert set takes {analyzer, label, config}.
var (
	MethodScanConfGet    = read(apiScanConf, "get", 1)
	MethodScanConfSet    = settingsWrite(apiScanConf, "set", 1, nil)
	MethodAdvisorConfGet = read(apiAdvisorConf, "get", 1)
	MethodAdvisorConfSet = settingsWrite(apiAdvisorConf, "set", 1, nil,
		client.Check{Param: "location", Is: client.IsNASPath, Optional: true})
	MethodChecklistList = read(apiChecklist, "list", 1)
	MethodAlertSet      = settingsWrite(apiChecklistAlert, "set", 1, nil)
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodFirewallGet, MethodFirewallConfGet, MethodProfileList, MethodProfileGet, MethodAdapterList, MethodGeoipList,
	MethodServiceGet, MethodPortInfoLoad,
	MethodAutoBlockGet, MethodAutoBlockSet, MethodRulesList, MethodRulesGet, MethodRulesCreate, MethodRulesDelete, MethodConnectionsGet,
	MethodSmartBlockGet, MethodSmartBlockSet, MethodDoSGet, MethodDoSSet,
	MethodScanConfGet, MethodScanConfSet, MethodAdvisorConfGet, MethodAdvisorConfSet, MethodChecklistList, MethodAlertSet,
}

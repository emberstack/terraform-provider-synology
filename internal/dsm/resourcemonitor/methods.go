// Package resourcemonitor is Resource Monitor's settings
// (SYNO.ResourceMonitor.Setting) and alarm rules
// (SYNO.ResourceMonitor.EventRule).
package resourcemonitor

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiSetting = "SYNO.ResourceMonitor.Setting"
	apiRule    = "SYNO.ResourceMonitor.EventRule"
)

// RulesLock is the key of the in-process lock every alarm rule write holds,
// from the read before it to the read that confirms it: DSM keeps the rules
// as one list, and a create is found by what it added to that list.
const RulesLock = apiRule

// CodeRuleExists answers an EventRule set for a type, service, resource and
// severity another rule has: DSM keeps one rule for each. DSM did not act.
const CodeRuleExists = 6106

var ruleCodes = map[int]string{
	CodeRuleExists: "an alarm rule for the same resource and severity exists",
}

// The methods. Setting get answers {enable_history}; set takes the same key.
// EventRule list answers every rule with a total; a rule's id is a string
// DSM builds from its type, service, resource and severity, such as
// "0_general_0_0", so there is one rule for each. set creates a rule when the
// request has no id and changes the rule with that id otherwise; delete takes
// id_list. Rules have no name, so their writes are settings writes: the guard
// cannot tell a test's rule from another one by name.
var (
	MethodSettingGet = client.Method{API: apiSetting, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSettingSet = client.Method{API: apiSetting, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}

	MethodRuleList   = client.Method{API: apiRule, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodRuleSet    = client.Method{API: apiRule, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: ruleCodes}
	MethodRuleDelete = client.Method{API: apiRule, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: ruleCodes}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodSettingGet, MethodSettingSet, MethodRuleList, MethodRuleSet, MethodRuleDelete}

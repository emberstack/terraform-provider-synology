// Package apppriv is SYNO.Core.AppPriv: which local users and groups may use
// an application (Control Panel > Application Privileges).
package apppriv

import "github.com/emberstack/terraform-provider-synology/internal/client"

const (
	appAPI  = "SYNO.Core.AppPriv.App"
	ruleAPI = "SYNO.Core.AppPriv.Rule"
)

// Codes DSM answers on SYNO.Core.AppPriv.Rule.
const (
	// CodeSystem answers a set naming a user or group DSM does not have.
	CodeSystem = 3400
	// CodeNoSuchPrincipal answers a get for a principal DSM does not have.
	CodeNoSuchPrincipal = 3401
)

var codes = map[int]string{
	CodeSystem:          "DSM refused the rules (a user or group it does not have)",
	CodeNoSuchPrincipal: "no such user or group",
}

// The methods. App list v3 takes offset and limit and answers applications
// [{app_id, name, grant_by_default, grant_type, isInternal, service_type,
// supportIP}] with a total; v1 does not offer list and v2 lacks
// grant_by_default. Rule list takes app_id and answers rules
// [{entity_type, entity_name, app_id, allow_ip, deny_ip}] without a total,
// an empty array for an app_id DSM does not have. entity_type is "user",
// "group", "everyone" (the default privilege) or a directory type.
//
// Rule set takes rules, a JSON array of such objects, and merges by
// (entity_type, entity_name, app_id): rules it does not name stay. It answers
// no data, and 3400 when a rule names a principal DSM does not have; it
// stores a rule for an app_id it does not have. Rule delete takes rules
// [{entity_type, entity_name, app_id}] and removes them. Allow is allow_ip
// ["0.0.0.0"] with deny_ip [], deny the reverse; other entries are addresses
// or networks ("192.0.2.0/255.255.255.0") the rule allows or denies. DSM
// drops a principal's rules when the principal is deleted.
var (
	MethodAppList  = client.Method{API: appAPI, Name: "list", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodRuleList = client.Method{API: ruleAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}

	ruleChecks = []client.Check{{Param: "rules", At: "[].entity_name", Is: client.IsName}}

	MethodRuleSet    = client.Method{API: ruleAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes, Checks: ruleChecks}
	MethodRuleDelete = client.Method{API: ruleAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes, Checks: ruleChecks}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodAppList, MethodRuleList, MethodRuleSet, MethodRuleDelete}

// Package quota is SYNO.Core.Quota: per-user and per-group quotas on shared
// folders.
package quota

import "github.com/emberstack/terraform-provider-synology/internal/client"

const api = "SYNO.Core.Quota"

// Codes DSM answers on SYNO.Core.Quota.
const (
	// CodeNotFound answers get and set for a user or group DSM does not
	// have, and a set naming a shared folder it does not have.
	CodeNotFound = 5401
)

var codes = map[int]string{
	CodeNotFound: "no such user, group or shared folder",
}

// The methods. get takes a user's or a group's name (subject_type "group"
// for a group) and support_share_quota true, and answers user_quota or
// group_quota: one entry per volume, {volume, quota_status, deduped,
// support_share_quota, shares}, each share {name, description, quota}, in
// MB, 0 for no limit; a user's share rows also carry group_limit (the limit
// its groups give it) and used (MB). set takes the name and user_quota or
// group_quota: a list of {share, quota} entries, only the rows that change;
// DSM merges them into the principal's other rows and answers no data.
//
// set has two descriptors with the same wire method, one per principal type,
// so the write guard checks the share of every entry: both the principal
// and every shared folder must carry the write prefix.
var (
	MethodGet = client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}

	MethodSetUser = client.Method{API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}, {Param: "user_quota", At: "[].share", Is: client.IsName}}}
	MethodSetGroup = client.Method{API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}, {Param: "group_quota", At: "[].share", Is: client.IsName}}}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodGet, MethodSetUser, MethodSetGroup}

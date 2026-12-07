// Package group is SYNO.Core.Group: local groups.
package group

import "github.com/emberstack/terraform-provider-synology/internal/client"

const (
	api       = "SYNO.Core.Group"
	memberAPI = "SYNO.Core.Group.Member"
)

// Codes DSM answers on SYNO.Core.Group.
const (
	// CodeNotFound answers a set or delete of a group that does not exist,
	// and a member list or change for one.
	CodeNotFound = 3205
	// CodeExists answers a create for a name that is taken.
	CodeExists = 3206
	// CodeBusy answers a members list while DSM applies a change to local
	// accounts, such as a user create running in parallel.
	CodeBusy = 3202
)

var (
	createCodes = map[int]string{CodeExists: "a group with this name already exists"}
	changeCodes = map[int]string{CodeNotFound: "no such group"}
)

// The methods. list returns names and descriptions without a gid; get takes
// names as a JSON array and returns those groups with their gid, plus an
// errors entry for each name DSM does not know. create and set take name and
// description as JSON strings and answer {gid, name}; delete takes a JSON
// array of names and answers {}.
var (
	MethodList = client.Method{API: api, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodGet  = client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

	MethodCreate = client.Method{API: api, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: createCodes, Checks: []client.Check{{Param: "name", Is: client.IsName}}}
	MethodSet    = client.Method{API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: changeCodes, Checks: []client.Check{{Param: "name", Is: client.IsName}}}
	MethodDelete = client.Method{API: api, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: changeCodes, Checks: []client.Check{{Param: "name", At: "[]", Is: client.IsName}}}
)

// The membership methods, on SYNO.Core.Group.Member. list with ingroup true
// returns the group's members ({name, uid, description}) with a total, every
// user for "users", and answers 3205 for a group DSM does not have. change
// takes the group as a JSON string and add_member and remove_member as JSON
// arrays of user names, acts before it answers, and answers {}. It answers
// success for a name that is no user and for removing a user who is not a
// member, and changes nothing for either; 3205 for a missing group.
var (
	MethodMemberList   = client.Method{API: memberAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: map[int]string{CodeNotFound: "no such group", CodeBusy: "DSM is applying another change to local accounts"}}
	MethodMemberChange = client.Method{
		API: memberAPI, Name: "change", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: changeCodes,
		Checks: []client.Check{
			{Param: "group", Is: client.IsName},
			{Param: "add_member", At: "[]", Is: client.IsName, Optional: true},
			{Param: "remove_member", At: "[]", Is: client.IsName, Optional: true},
		},
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodList, MethodGet, MethodCreate, MethodSet, MethodDelete, MethodMemberList, MethodMemberChange}

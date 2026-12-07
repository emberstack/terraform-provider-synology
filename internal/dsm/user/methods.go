// Package user is SYNO.Core.User: local accounts.
package user

import "github.com/emberstack/terraform-provider-synology/internal/client"

const api = "SYNO.Core.User"

// Codes DSM answers on SYNO.Core.User.
const (
	// CodeNotFound answers a set of a user that does not exist, and a get of
	// a name DSM does not have. get answers it too when additional asks for
	// a key get does not offer (uid, 2fa_status), so it never decides
	// absence: the list does.
	CodeNotFound = 3106
	// CodeExists answers a create for a name that is taken.
	CodeExists = 3107
	// CodeDeleteNotFound answers a delete of a user that does not exist.
	CodeDeleteNotFound = 3101
	// CodeBusy answers a create while DSM applies another change to local
	// accounts; DSM did not act.
	CodeBusy = 3112
)

// The methods. Every value is JSON text, and DSM stores the password decoded,
// quotes and backslashes included. create and set answer {name, uid}; a set
// without a key keeps that field. delete takes the name as a JSON string and
// answers {errors: [3102]} even when the user is gone, so only the list
// decides whether it worked. User writes need an Auth v7 session.
//
// create and set also take expired ("normal", "now" for a disabled account,
// or a date "Y/n/j" such as "2027/1/5"), cannot_chg_passwd and
// passwd_never_expire. DSM answers success to an expired value it cannot
// read, such as "2027-01-05", and keeps the old one; it keeps
// passwd_never_expire true while password expiry is off. Only a read shows
// what it stored.
//
// list returns uid, description, email, expired, passwd_never_expire and
// 2fa_status when additional asks for them, and ignores cannot_chg_passwd,
// member_of and the password fields. get takes the name as a JSON string or
// array, matches it case-insensitively, and returns those fields; it answers
// 3106 when additional asks for uid or 2fa_status.
var (
	MethodList = client.Method{API: api, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodGet  = client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: map[int]string{CodeNotFound: "no such user"}}

	MethodCreate = client.Method{
		API: api, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
		Codes:  map[int]string{CodeExists: "a user with this name already exists", CodeBusy: "DSM is applying another change to local accounts"},
	}
	MethodSet = client.Method{
		API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
		Codes:  map[int]string{CodeNotFound: "no such user"},
	}
	MethodDelete = client.Method{
		API: api, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
		Codes:  map[int]string{CodeDeleteNotFound: "no such user"},
	}

	// MethodPasswordExpiryGet reads the password-expiry setting group
	// (SYNO.Core.User.PasswordExpiry): password_expire_enable and its
	// dependent fields. The provider only reads it.
	MethodPasswordExpiryGet = client.Method{API: api + ".PasswordExpiry", Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodList, MethodGet, MethodCreate, MethodSet, MethodDelete, MethodPasswordExpiryGet}

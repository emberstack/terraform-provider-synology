// Package delegation is SYNO.Core.ActionPriv: delegated administration roles
// of local users and groups (Control Panel > User & Group > Delegation).
package delegation

import "github.com/emberstack/terraform-provider-synology/internal/client"

const (
	api     = "SYNO.Core.ActionPriv"
	roleAPI = "SYNO.Core.ActionPriv.Role"
)

// Codes DSM answers on SYNO.Core.ActionPriv. Their errors entry is a string,
// such as "Read DB failed", which the provider never shows.
const (
	// CodeBadParameters answers a get whose name is not a JSON array.
	CodeBadParameters = 2
	// CodeReadFailed answers a get for a principal DSM does not have. It is
	// not decisive: absence is decided from the user or group list.
	CodeReadFailed = 3
	// CodeWriteFailed answers a set for a principal DSM does not have.
	CodeWriteFailed = 4
	// CodeTooMany answers a set when DSM holds as many delegated principals
	// as it allows.
	CodeTooMany = 5
)

var codes = map[int]string{
	CodeBadParameters: "DSM could not read the parameters",
	CodeReadFailed:    "DSM could not read the principal's roles (no such user or group)",
	CodeWriteFailed:   "DSM could not write the principal's roles (no such user or group)",
	CodeTooMany:       "too many delegated principals",
}

// The methods. Role list takes no parameters and answers roles[{priv_id,
// title, desc}]. get takes type ("user" or "group") and name, a JSON array,
// and answers privileges[{priv_id, state}], where state is "full" for a role
// every named principal holds. set takes type, name (a JSON array),
// add_roles and delete_roles (JSON arrays of priv_id), acts before it
// answers and answers no data; it needs no password confirmation. set stores
// any priv_id it is sent, also one Role list does not have, and ignores a
// delete of a role the principal does not hold. DSM drops a principal's
// roles when the principal is deleted.
var (
	MethodRoleList = client.Method{API: roleAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodGet      = client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodSet      = client.Method{
		API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: []client.Check{{Param: "name", At: "[]", Is: client.IsName}},
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodRoleList, MethodGet, MethodSet}

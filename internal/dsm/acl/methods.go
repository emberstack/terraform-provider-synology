// Package acl is SYNO.Core.ACL: the Windows ACL of folders and files inside
// shared folders.
package acl

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const api = "SYNO.Core.ACL"

// TaskScope is the write-guard scope of the task ids set answers.
const TaskScope = api + ".task"

// Codes DSM answers on SYNO.Core.ACL.
const (
	// CodeBadPath answers a path that is not on a volume DSM has, such as a
	// shared folder's NAS path or a path in a shared folder that does not
	// exist.
	CodeBadPath = 403
	// CodeNoPath answers get and set for a path that does not exist inside
	// a shared folder that does.
	CodeNoPath = 6200
	// CodeTooMany answers a set with more entries than DSM keeps (200).
	CodeTooMany = 3321
	// CodeUnsupported answers a set on a volume or mount point without ACL
	// support.
	CodeUnsupported      = 6201
	CodeUnsupportedMount = 6212
	// CodeAdministrators answers an entry for the administrators group or
	// one of its members.
	CodeAdministrators = 6210
	// CodeBadPrincipal answers an entry naming a user or group DSM does not
	// have.
	CodeBadPrincipal = 6211
	// CodeQuota and CodeXattr answer a set the file system has no room for.
	CodeQuota = 6213
	CodeXattr = 6216
)

var codes = map[int]string{
	CodeBadPath:          "not a path on a volume",
	CodeNoPath:           "no such path",
	CodeTooMany:          "too many ACL entries",
	CodeUnsupported:      "the volume does not support ACLs",
	CodeUnsupportedMount: "the mount point does not support ACLs",
	CodeAdministrators:   "administrators should not get ACL entries",
	CodeBadPrincipal:     "no such user or group",
	CodeQuota:            "quota exceeded",
	CodeXattr:            "too many extended attributes",
}

// setTimeout bounds one set attempt: DSM answers a non-recursive set when it
// has written the folder's ACL.
const setTimeout = 5 * time.Minute

// The methods. get takes type "all" (explicit and inherited entries), a path
// on the volume (file_path, /volumeN/share/...) and include_noname_rules,
// and answers {acl: [...], acl_editable, change_permission, is_acl,
// is_inherited}; each entry {owner_type (user, group, owner, everyone),
// owner_name, owner_id, permission_type (allow, deny), permission (13
// flags), inherit {child_files, child_folders, this_folder,
// all_descendants}, level (0 explicit, 1 and up inherited)}.
// check_self_denied takes the same parameters as set and answers
// {is_denied}: whether the signed-in account would lose access. set takes
// file_path and files (the path on the volume), dirPaths (the NAS path),
// change_acl, rules (the explicit entries), inherited and acl_recur, and
// answers {task_id}: DSM applies the ACL as a background task, also without
// acl_recur. status takes the task id and answers {finished}; stop ends the
// task, as DSM's dialog does once it finished. The provider never sets
// acl_recur, which rewrites every descendant's ACL. check_self_denied
// answers a principal DSM does not have with CodeBadPrincipal, while set
// starts a task for it anyway.
var (
	MethodGet         = client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodCheckDenied = client.Method{API: api, Name: "check_self_denied", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodStatus      = client.Method{API: api, Name: "status", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodStop        = client.Method{API: api, Name: "stop", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: []client.Check{{Param: "task_id", Is: client.IsSeenID, Scope: TaskScope}}}
	MethodSet = client.Method{
		API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes, Timeout: setTimeout,
		Checks: []client.Check{
			{Param: "file_path", Is: client.IsRealPath, Depth: 2},
			{Param: "files", Is: client.IsRealPath, Depth: 2},
			{Param: "dirPaths", Is: client.IsNASPath, Depth: 2},
		},
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodGet, MethodCheckDenied, MethodSet, MethodStatus, MethodStop}

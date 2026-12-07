package acl

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Permissions are the 13 ACL permission flags, in DSM's names.
var Permissions = []string{
	"read_data", "write_data", "exe_file", "append_data", "delete", "delete_sub",
	"read_attr", "write_attr", "read_ext_attr", "write_ext_attr", "read_perm", "change_perm", "take_ownership",
}

// Owner types DSM names an entry's principal by. Owner and Everyone carry the
// fixed names OwnerName and EveryoneName.
const (
	OwnerUser     = "user"
	OwnerGroup    = "group"
	OwnerOwner    = "owner"
	OwnerEveryone = "everyone"

	OwnerName    = "Owner"
	EveryoneName = "Everyone"
)

// Entry is one access-control entry as DSM holds it.
type Entry struct {
	// OwnerType is user, group, owner or everyone.
	OwnerType string
	// OwnerName is the principal's name; Owner or Everyone for those types,
	// and empty for a principal DSM does not recognise.
	OwnerName string
	// OwnerID is the uid or gid, when DSM gives one.
	OwnerID *int64
	// Deny is a deny entry; otherwise it allows.
	Deny bool
	// Permissions are the flags the entry sets, by DSM name.
	Permissions map[string]bool
	// ChildFiles, ChildFolders and ThisFolder are where it applies;
	// AllDescendants is false for an entry that does not propagate below the
	// first level.
	ChildFiles     bool
	ChildFolders   bool
	ThisFolder     bool
	AllDescendants bool
	// Level is 0 for an explicit entry, and how far up it comes from for an
	// inherited one.
	Level int64
}

// ACL is the access-control list of one path.
type ACL struct {
	Entries []Entry
	// Inherited is set while the path inherits its parent's entries.
	Inherited bool
	// IsACL is set when the path has a Windows ACL; Editable when DSM lets it
	// be changed.
	IsACL    bool
	Editable bool
}

// Explicit returns the entries set on the path itself.
func (a ACL) Explicit() []Entry {
	var out []Entry

	for _, e := range a.Entries {
		if e.Level == 0 {
			out = append(out, e)
		}
	}

	return out
}

// Get reads the ACL of a path on a volume (/volumeN/share/...). DSM answers
// a missing path with CodeNoPath, or CodeBadPath when its shared folder is
// missing too. Every entry must carry its owner type,
// permission type, level and every flag: explicit entries are written back
// whole.
func Get(ctx context.Context, c *client.Client, realPath string) (ACL, error) {
	var data map[string]json.RawMessage

	err := c.Call(ctx, MethodGet, client.Params{"type": "all", "file_path": realPath, "include_noname_rules": true}, &data)
	if err != nil {
		return ACL{}, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: what}
	}

	top := dsm.Object(data)

	raw, ok := data["acl"]
	if !ok {
		return ACL{}, unexpected("the reply has no acl list")
	}

	items, err := dsm.DecodeArray(MethodGet, raw)
	if err != nil {
		return ACL{}, err
	}

	out := ACL{Entries: make([]Entry, 0, len(items))}

	for _, b := range []struct {
		key    string
		target *bool
	}{{"is_inherited", &out.Inherited}, {"is_acl", &out.IsACL}, {"acl_editable", &out.Editable}} {
		v := top.Bool(b.key)
		if v == nil {
			return ACL{}, unexpected("the reply lacks " + b.key)
		}

		*b.target = *v
	}

	for _, item := range items {
		e, ok := decodeEntry(item)
		if !ok {
			return ACL{}, unexpected("an ACL entry lacks its owner type, permission type, level or a flag")
		}

		out.Entries = append(out.Entries, e)
	}

	return out, nil
}

func decodeEntry(item dsm.Object) (Entry, bool) {
	ownerType, kind, level := item.String("owner_type"), item.String("permission_type"), item.Int("level")
	if ownerType == nil || kind == nil || level == nil || (*kind != "allow" && *kind != "deny") {
		return Entry{}, false
	}

	var perm, inherit dsm.Object
	if json.Unmarshal(item["permission"], &perm) != nil || json.Unmarshal(item["inherit"], &inherit) != nil {
		return Entry{}, false
	}

	e := Entry{OwnerType: *ownerType, OwnerID: item.Int("owner_id"), Deny: *kind == "deny", Level: *level, Permissions: map[string]bool{}}
	if name := item.String("owner_name"); name != nil {
		e.OwnerName = *name
	}

	for _, p := range Permissions {
		v := perm.Bool(p)
		if v == nil {
			return Entry{}, false
		}

		e.Permissions[p] = *v
	}

	for key, target := range map[string]*bool{
		"child_files": &e.ChildFiles, "child_folders": &e.ChildFolders, "this_folder": &e.ThisFolder, "all_descendants": &e.AllDescendants,
	} {
		v := inherit.Bool(key)
		if v == nil {
			return Entry{}, false
		}

		*target = *v
	}

	return e, true
}

// wire builds the entry as set takes it.
func (e Entry) wire() map[string]any {
	perm := map[string]bool{}
	for _, p := range Permissions {
		perm[p] = e.Permissions[p]
	}

	kind := "allow"
	if e.Deny {
		kind = "deny"
	}

	out := map[string]any{
		"owner_type":      e.OwnerType,
		"owner_name":      e.OwnerName,
		"permission_type": kind,
		"permission":      perm,
		"inherit": map[string]bool{
			"child_files": e.ChildFiles, "child_folders": e.ChildFolders, "this_folder": e.ThisFolder, "all_descendants": e.AllDescendants,
		},
	}

	if e.OwnerID != nil {
		out["owner_id"] = *e.OwnerID
	}

	return out
}

// Same reports whether two entries grant the same thing to the same
// principal, ignoring the owner id and level.
func Same(a, b Entry) bool {
	if a.OwnerType != b.OwnerType || a.OwnerName != b.OwnerName || a.Deny != b.Deny ||
		a.ChildFiles != b.ChildFiles || a.ChildFolders != b.ChildFolders || a.ThisFolder != b.ThisFolder || a.AllDescendants != b.AllDescendants {
		return false
	}

	for _, p := range Permissions {
		if a.Permissions[p] != b.Permissions[p] {
			return false
		}
	}

	return true
}

// SameEntries reports whether two lists hold the same entries in the same
// order.
func SameEntries(a, b []Entry) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if !Same(a[i], b[i]) {
			return false
		}
	}

	return true
}

// Change is a complete explicit ACL for one path: the entries, and whether the
// path inherits its parent's.
type Change struct {
	// RealPath is the path on the volume, /volumeN/share/...; NASPath the same
	// path as File Station names it, /share/....
	RealPath string
	NASPath  string
	Entries  []Entry
	Inherit  bool
}

func (ch Change) params() client.Params {
	rules := make([]map[string]any, 0, len(ch.Entries))
	for _, e := range ch.Entries {
		rules = append(rules, e.wire())
	}

	return client.Params{
		"file_path":  ch.RealPath,
		"files":      ch.RealPath,
		"dirPaths":   ch.NASPath,
		"change_acl": true,
		"rules":      rules,
		"inherited":  ch.Inherit,
		"acl_recur":  false,
	}
}

// SelfDenied asks DSM whether the change would deny the signed-in account
// access to the path.
func SelfDenied(ctx context.Context, c *client.Client, ch Change) (bool, error) {
	var data struct {
		IsDenied *bool `json:"is_denied"`
	}

	if err := c.Call(ctx, MethodCheckDenied, ch.params(), &data); err != nil {
		return false, err
	}

	if data.IsDenied == nil {
		return false, &client.UnexpectedReplyError{API: MethodCheckDenied.API, Method: MethodCheckDenied.Name, What: "the reply has no is_denied"}
	}

	return *data.IsDenied, nil
}

// Set writes the path's explicit entries and inheritance, not recursively.
// DSM applies them as a background task: Set returns its id, registered with
// the write guard under the path's shared folder, or "" when DSM named none.
func Set(ctx context.Context, c *client.Client, ch Change) (string, error) {
	defer dsm.Serialize(c, api+"/"+ch.RealPath)()

	var data dsm.Object
	if err := c.Call(ctx, MethodSet, ch.params(), &data); err != nil {
		return "", err
	}

	id := data.String("task_id")
	if id == nil || *id == "" {
		return "", nil
	}

	c.SeeID(TaskScope, *id, client.NASPathSegments(ch.NASPath)[0])

	return *id, nil
}

// TaskFinished reports whether the task a set started has finished.
func TaskFinished(ctx context.Context, c *client.Client, id string) (bool, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodStatus, client.Params{"task_id": id}, &data); err != nil {
		return false, err
	}

	finished := data.Bool("finished")
	if finished == nil {
		return false, &client.UnexpectedReplyError{API: MethodStatus.API, Method: MethodStatus.Name, What: "the reply has no finished"}
	}

	return *finished, nil
}

// StopTask ends the task a set started, as DSM's dialog does once it
// finished.
func StopTask(ctx context.Context, c *client.Client, id string) error {
	return c.Call(ctx, MethodStop, client.Params{"task_id": id}, nil)
}

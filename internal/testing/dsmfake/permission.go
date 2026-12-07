package dsmfake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// codePrincipalNotFound answers a permission set naming a missing principal.
const codePrincipalNotFound = 3300

// permission serves SYNO.Core.Share.Permission the way DSM answers it. list
// returns a row for every principal of the type; set merges the rows it is
// sent and logs each change in order. Callers hold f.mu.
func (f *Fake) permission(w http.ResponseWriter, method string, form url.Values) {
	str := func(key string) string {
		var v string
		if err := json.Unmarshal([]byte(form.Get(key)), &v); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.%s %s is not a JSON string", method, key)
		}

		return v
	}

	share, kind := str("name"), str("user_group_type")

	exists := false
	for _, sh := range f.Shares {
		if sh["name"] == share {
			exists = true
		}
	}

	if !exists {
		replyFail(w, codeShareNotFound)
		return
	}

	var principals []map[string]any
	switch kind {
	case "local_user":
		principals = f.Users
	case "local_group":
		principals = f.Groups
	default:
		f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.%s user_group_type %q", method, kind)
		replyFail(w, 101)
		return
	}

	known := map[string]bool{}
	for _, pr := range principals {
		known[pr["name"].(string)] = true
	}

	if f.perms[share] == nil {
		f.perms[share] = map[string]map[string]string{}
	}

	if f.perms[share][kind] == nil {
		f.perms[share][kind] = map[string]string{}
	}

	current := f.perms[share][kind]

	switch method {
	case "list":
		if str("action") != "enum" {
			f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.list without action enum")
		}

		// with_inherit adds a user's effective access: rw, ro or - (none).
		// The fake knows no group membership, so the built-in admin reads
		// rw and every other user what it holds. Groups always read -.
		withInherit := form.Get("with_inherit") == "true"

		items := make([]map[string]any, 0, len(principals))
		for _, pr := range principals {
			name := pr["name"].(string)
			a := current[name]
			item := map[string]any{
				"name": name, "is_readonly": a == "read_only", "is_writable": a == "read_write", "is_deny": a == "deny",
				"is_admin": name == "admin" || name == "administrators", "is_custom": f.custom[share+"/"+kind+"/"+name],
			}

			if withInherit {
				switch {
				case kind == "local_group":
					item["inherit"] = "-"
				case a == "read_write" || name == "admin":
					item["inherit"] = "rw"
				case a == "read_only":
					item["inherit"] = "ro"
				default:
					item["inherit"] = "-"
				}
			}

			items = append(items, item)
		}

		replyOK(w, map[string]any{"items": items, "total": len(items)})
	case "set":
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal([]byte(form.Get("permissions")), &rows); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.set permissions is not a JSON array of objects")
			replyFail(w, 101)
			return
		}

		for _, row := range rows {
			var name string
			var ro, rw, deny bool
			if json.Unmarshal(row["name"], &name) != nil || json.Unmarshal(row["is_readonly"], &ro) != nil ||
				json.Unmarshal(row["is_writable"], &rw) != nil || json.Unmarshal(row["is_deny"], &deny) != nil {
				f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.set row without name and the three access flags")
				replyFail(w, 101)
				return
			}

			if _, ok := row["is_custom"]; !ok {
				f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.set row %s is not the row DSM listed", name)
			}

			if !known[name] {
				replyFail(w, codePrincipalNotFound)
				return
			}

			a := ""
			switch {
			case btoi(ro)+btoi(rw)+btoi(deny) > 1:
				f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.set row %s sets more than one access flag", name)
			case deny:
				a = "deny"
			case rw:
				a = "read_write"
			case ro:
				a = "read_only"
			}

			if a == current[name] {
				f.t.Errorf("dsmfake: SYNO.Core.Share.Permission.set sent row %s without a change; DSM merges, so only changed rows are sent", name)
			} else {
				f.permWrites = append(f.permWrites, fmt.Sprintf("%s:%s=%s", kind, name, a))
			}

			if a == "" {
				delete(current, name)
			} else {
				current[name] = a
			}
		}

		replyOK(w, nil)
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}

	return 0
}

// SetPermission gives a principal an explicit permission on a share, as if
// set in DSM. An empty access removes it.
func (f *Fake) SetPermission(share, kind, name, access string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.perms[share] == nil {
		f.perms[share] = map[string]map[string]string{}
	}

	if f.perms[share][kind] == nil {
		f.perms[share][kind] = map[string]string{}
	}

	if access == "" {
		delete(f.perms[share][kind], name)
	} else {
		f.perms[share][kind][name] = access
	}
}

// SetCustomPermission marks a principal's permission on a share as custom, as
// an advanced access-control entry set in DSM would.
func (f *Fake) SetCustomPermission(share, kind, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.custom[share+"/"+kind+"/"+name] = true
}

// Permission returns a principal's explicit permission on a share, or "".
func (f *Fake) Permission(share, kind, name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.perms[share][kind][name]
}

// PermissionWrites returns every permission change in order, as
// "type:name=access" with an empty access for a removal.
func (f *Fake) PermissionWrites() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.permWrites...)
}

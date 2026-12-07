package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Delegated administration (SYNO.Core.ActionPriv): roles per principal. As
// DSM does, set stores any role id it is sent, and roles of principals that
// no longer exist are not read.

var delegationRoles = []string{"local_account", "directory_account", "shared_folder", "login", "system_monitoring", "service"}

type delegationState struct {
	// roles holds roles by "user:<name>" or "group:<name>".
	roles map[string]map[string]bool
}

func init() {
	register(map[string]API{
		"SYNO.Core.ActionPriv":      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.ActionPriv.Role": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch key {
		case "SYNO.Core.ActionPriv.Role.list":
			roles := make([]map[string]any, 0, len(delegationRoles))
			for _, id := range delegationRoles {
				roles = append(roles, map[string]any{"priv_id": id, "title": "delegation:role_" + id, "desc": "delegation:role_" + id + "_desc"})
			}

			replyOK(w, map[string]any{"roles": roles})
		case "SYNO.Core.ActionPriv.get", "SYNO.Core.ActionPriv.set":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.actionPriv(w, method, form)
		default:
			return false
		}

		return true
	})
}

func (f *Fake) delegation() *delegationState {
	return familyState(f, "delegation", func() *delegationState {
		return &delegationState{roles: map[string]map[string]bool{}}
	})
}

// principalExists reports whether DSM has a user (typ "user") or group
// (typ "group") of that name. Callers hold f.mu.
func (f *Fake) principalExists(typ, name string) bool {
	switch typ {
	case "user":
		return f.userIndex(name) >= 0
	case "group":
		return f.groupIndex(name) >= 0
	}

	return false
}

// actionPriv serves SYNO.Core.ActionPriv get and set. Callers hold f.mu.
func (f *Fake) actionPriv(w http.ResponseWriter, method string, form url.Values) {
	var typ string
	var names []string

	if json.Unmarshal([]byte(form.Get("type")), &typ) != nil || json.Unmarshal([]byte(form.Get("name")), &names) != nil || len(names) == 0 {
		replyFail(w, 2)
		return
	}

	for _, n := range names {
		if !f.principalExists(typ, n) {
			if method == "get" {
				replyFail(w, 3)
			} else {
				replyFail(w, 4)
			}

			return
		}
	}

	state := f.delegation()

	switch method {
	case "get":
		f.readHooks("SYNO.Core.ActionPriv.get")

		count := map[string]int{}
		for _, n := range names {
			for role := range state.roles[typ+":"+n] {
				count[role]++
			}
		}

		privileges := []map[string]any{}
		for _, role := range sortedKeys(count) {
			s := "half"
			if count[role] == len(names) {
				s = "full"
			}

			privileges = append(privileges, map[string]any{"priv_id": role, "state": s})
		}

		replyOK(w, map[string]any{"privileges": privileges})
	case "set":
		var add, remove []string
		if json.Unmarshal([]byte(form.Get("add_roles")), &add) != nil || json.Unmarshal([]byte(form.Get("delete_roles")), &remove) != nil {
			f.t.Errorf("dsmfake: SYNO.Core.ActionPriv.set add_roles and delete_roles must be JSON arrays")
			replyFail(w, 2)
			return
		}

		for _, n := range names {
			key := typ + ":" + n
			if state.roles[key] == nil {
				state.roles[key] = map[string]bool{}
			}

			for _, r := range add {
				state.roles[key][r] = true
			}

			for _, r := range remove {
				delete(state.roles[key], r)
			}
		}

		// DSM answers a set with no data.
		replyOK(w, nil)
	}
}

// SetRoles gives a principal ("user" or "group") exactly these roles, as an
// administrator would in DSM.
func (f *Fake) SetRoles(typ, name string, roles ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	set := map[string]bool{}
	for _, r := range roles {
		set[r] = true
	}

	f.delegation().roles[typ+":"+name] = set
}

// Roles returns a principal's roles, sorted and joined with commas.
func (f *Fake) Roles(typ, name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var roles []string
	for r := range f.delegation().roles[typ+":"+name] {
		roles = append(roles, r)
	}

	sort.Strings(roles)

	return strings.Join(roles, ",")
}

// SetRolesOnRead gives a principal exactly these roles right before the nth
// roles read from now answers.
func (f *Fake) SetRolesOnRead(nth int, typ, name string, roles ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.ActionPriv.get", nth, func() {
		set := map[string]bool{}
		for _, r := range roles {
			set[r] = true
		}

		f.delegation().roles[typ+":"+name] = set
	})
}

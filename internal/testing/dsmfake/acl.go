package dsmfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// Windows ACLs: SYNO.Core.ACL, keyed by the path on the volume. A shared
// folder starts with one explicit entry, administrators allowed everything
// but change_perm and take_ownership; a folder inside it inherits its
// parent's entries one level up.

// Codes DSM answers SYNO.Core.ACL with.
const (
	codeACLBadPath      = 403
	codeACLNoPath       = 6200
	codeACLBadPrincipal = 6211
)

func init() {
	register(map[string]API{
		"SYNO.Core.ACL": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch key {
		case "SYNO.Core.ACL.get", "SYNO.Core.ACL.set", "SYNO.Core.ACL.status", "SYNO.Core.ACL.stop":
		default:
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		f.acl(w, method, form)

		return true
	})
}

// aclNode is the ACL the fake keeps for one NAS path.
type aclNode struct {
	explicit  []map[string]any
	inherited bool
}

type aclState struct {
	nodes map[string]*aclNode
	// locked holds the paths get reports as not editable.
	locked map[string]bool
	sets   int
	// unfinished makes status answer that a set's task still runs.
	unfinished bool
	// tasks holds the set tasks: whether each was stopped.
	tasks map[string]bool
	// failed holds the code a failed task's status answers.
	failed map[string]int
	// failNext makes the next set's task fail with this code.
	failNext int
	// after counts the gets before pending replaces a path's explicit
	// entries, as a change made in DSM between two reads.
	after   int
	pending func()
}

func newACLState() *aclState {
	return &aclState{nodes: map[string]*aclNode{}, locked: map[string]bool{}, tasks: map[string]bool{}, failed: map[string]int{}}
}

var aclFlags = []string{
	"read_data", "write_data", "exe_file", "append_data", "delete", "delete_sub",
	"read_attr", "write_attr", "read_ext_attr", "write_ext_attr", "read_perm", "change_perm", "take_ownership",
}

func adminsEntry() map[string]any {
	perm := map[string]any{}
	for _, p := range aclFlags {
		perm[p] = p != "change_perm" && p != "take_ownership"
	}

	return map[string]any{
		"owner_type": "group", "owner_name": "administrators", "owner_id": 101, "permission_type": "allow",
		"permission": perm,
		"inherit":    map[string]any{"child_files": true, "child_folders": true, "this_folder": true, "all_descendants": true},
	}
}

// aclNAS turns a path on the volume into its NAS path, or "" when it names
// nothing the fake has. Callers hold f.mu.
func (f *Fake) aclNAS(path string) string {
	for _, sh := range f.Shares {
		vol, _ := sh["vol_path"].(string)
		name, _ := sh["name"].(string)
		root := vol + "/" + name

		if path == root {
			return "/" + name
		}

		if rest, ok := strings.CutPrefix(path, root+"/"); ok {
			nas := "/" + name + "/" + rest
			if n := f.fs[nas]; n != nil {
				return nas
			}
		}
	}

	return ""
}

// aclOf returns the node for a NAS path, creating the default one. Callers
// hold f.mu.
func (f *Fake) aclOf(nas string) *aclNode {
	s := familyState(f, "acl", newACLState)
	if n := s.nodes[nas]; n != nil {
		return n
	}

	n := &aclNode{inherited: true}
	if strings.Count(nas, "/") == 1 {
		n = &aclNode{explicit: []map[string]any{adminsEntry()}}
	}

	s.nodes[nas] = n

	return n
}

// aclEntries lists a path's entries, explicit ones first at level 0, then
// what it inherits with the level it comes from. Callers hold f.mu.
func (f *Fake) aclEntries(nas string) []map[string]any {
	n := f.aclOf(nas)

	var out []map[string]any
	for _, e := range n.explicit {
		c := maps.Clone(e)
		c["level"] = 0
		out = append(out, c)
	}

	if n.inherited && strings.Count(nas, "/") > 1 {
		for _, e := range f.aclEntries(path.Dir(nas)) {
			c := maps.Clone(e)
			c["level"] = e["level"].(int) + 1
			out = append(out, c)
		}
	}

	return out
}

func (f *Fake) acl(w http.ResponseWriter, method string, form url.Values) {
	key := "SYNO.Core.ACL." + method
	s := familyState(f, "acl", newACLState)

	// A set's task finishes at once, unless a test keeps it running.
	if method == "status" || method == "stop" {
		id := f.jsonString(key, "task_id", form)
		if _, ok := s.tasks[id]; !ok {
			replyFail(w, 101)
			return
		}

		if method == "stop" {
			s.tasks[id] = true
			replyOK(w, nil)

			return
		}

		// A stopped task is gone: DSM answers 117.
		switch {
		case s.tasks[id]:
			replyFail(w, 117)
		case s.failed[id] == codeACLBadPrincipal:
			replyFail(w, s.failed[id])
		case s.failed[id] != 0:
			// Only FailNextACLTask sets another code.
			replyFault(w, s.failed[id])
		default:
			replyOK(w, map[string]any{"finished": !s.unfinished})
		}

		return
	}

	path := f.jsonString(key, "file_path", form)

	nas := f.aclNAS(path)
	if nas == "" {
		// A missing path inside a shared folder DSM has answers 6200;
		// anything else is not a path on a volume.
		code := codeACLBadPath
		for _, sh := range f.Shares {
			if vol, _ := sh["vol_path"].(string); strings.HasPrefix(path, vol+"/"+fmt.Sprint(sh["name"])+"/") {
				code = codeACLNoPath
			}
		}

		replyFail(w, code)

		return
	}

	if method == "get" {
		if s.pending != nil {
			if s.after == 0 {
				s.pending()
				s.pending = nil
			} else {
				s.after--
			}
		}

		if form.Get("type") != `"all"` {
			f.t.Errorf(`dsmfake: %s type is not "all"`, key)
		}

		entries := f.aclEntries(nas)
		if entries == nil {
			entries = []map[string]any{}
		}

		replyOK(w, map[string]any{
			"acl": entries, "acl_editable": !s.locked[nas], "change_permission": true, "is_acl": true, "is_inherited": f.aclOf(nas).inherited,
		})

		return
	}

	for _, p := range []string{"files", "dirPaths", "change_acl", "rules", "inherited", "acl_recur"} {
		if _, ok := form[p]; !ok {
			f.t.Errorf("dsmfake: %s without %s", key, p)
		}
	}

	if f.jsonString(key, "files", form) != path || f.jsonString(key, "dirPaths", form) != nas {
		f.t.Errorf("dsmfake: %s files or dirPaths name another path than file_path", key)
	}

	var rules []map[string]any
	if err := json.Unmarshal([]byte(form.Get("rules")), &rules); err != nil {
		f.t.Errorf("dsmfake: %s rules is not a JSON array of objects", key)
		replyFail(w, 101)

		return
	}

	var inherited, recur bool
	_ = json.Unmarshal([]byte(form.Get("inherited")), &inherited)
	_ = json.Unmarshal([]byte(form.Get("acl_recur")), &recur)

	if recur {
		f.neverSent("%s with acl_recur; the provider never rewrites descendants", key)
	}

	for _, r := range rules {
		ownerType, _ := r["owner_type"].(string)
		ownerName, _ := r["owner_name"].(string)

		var principals []map[string]any

		switch ownerType {
		case "user":
			principals = f.Users
		case "group":
			principals = f.Groups
		}

		if principals != nil {
			known := false
			for _, p := range principals {
				if p["name"] == ownerName {
					known = true
				}
			}

			if !known {
				// DSM takes the set and fails its task.
				s.sets++
				id := fmt.Sprintf("tf-test/setacl%04d", s.sets)
				s.tasks[id] = false
				s.failed[id] = codeACLBadPrincipal
				replyOK(w, map[string]any{"task_id": id})

				return
			}
		}
	}

	stored := make([]map[string]any, 0, len(rules))
	for _, r := range rules {
		c := maps.Clone(r)
		if c["owner_type"] == "user" || c["owner_type"] == "group" {
			c["owner_id"] = 1000
		}

		stored = append(stored, c)
	}

	s.sets++
	id := fmt.Sprintf("tf-test/setacl%04d", s.sets)
	s.tasks[id] = false

	if s.failNext != 0 {
		s.failed[id], s.failNext = s.failNext, 0
	} else {
		n := f.aclOf(nas)
		n.explicit, n.inherited = stored, inherited
	}

	replyOK(w, map[string]any{"task_id": id})
}

// SetACL replaces a NAS path's explicit ACL entries, as a change made in DSM.
// Each entry is DSM's object.
func (f *Fake) SetACL(nas string, inherited bool, explicit []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := f.aclOf(nas)
	n.explicit, n.inherited = explicit, inherited
}

// LockACL makes DSM report a NAS path's ACL as not editable.
func (f *Fake) LockACL(nas string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "acl", newACLState).locked[nas] = true
}

// KeepACLTasksRunning makes every ACL set apply its entries while its task
// never reports that it finished.
func (f *Fake) KeepACLTasksRunning() {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "acl", newACLState).unfinished = true
}

// FailNextACLTask makes the task of the next ACL set fail with code, without
// applying it.
func (f *Fake) FailNextACLTask(code int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "acl", newACLState).failNext = code
}

// SetACLAfterGets replaces a NAS path's explicit entries once that many more
// gets have been answered, as a change made in DSM between a refresh and an
// apply.
func (f *Fake) SetACLAfterGets(gets int, nas string, inherited bool, explicit []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := familyState(f, "acl", newACLState)
	s.after = gets
	s.pending = func() {
		n := f.aclOf(nas)
		n.explicit, n.inherited = explicit, inherited
	}
}

// ACLTasksStopped reports whether every ACL task was stopped.
func (f *Fake) ACLTasksStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, stopped := range familyState(f, "acl", newACLState).tasks {
		if !stopped {
			return false
		}
	}

	return true
}

// ACLSets counts the ACL writes.
func (f *Fake) ACLSets() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return familyState(f, "acl", newACLState).sets
}

// ACLExplicit returns a NAS path's explicit entries and whether it inherits.
func (f *Fake) ACLExplicit(nas string) ([]map[string]any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := f.aclOf(nas)

	return append([]map[string]any(nil), n.explicit...), n.inherited
}

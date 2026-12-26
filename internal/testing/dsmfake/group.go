package dsmfake

import (
	"encoding/json"
	"net/http"
)

// Codes DSM answers SYNO.Core.Group with.
const (
	codeGroupNotFound = 3205
	codeGroupExists   = 3206
)

// group serves SYNO.Core.Group the way DSM answers it. Callers hold f.mu.
func (f *Fake) group(w http.ResponseWriter, method, rawName, rawDescription string) {
	decodeString := func(raw string) (string, bool) {
		var s string
		return s, json.Unmarshal([]byte(raw), &s) == nil
	}

	switch method {
	case "list":
		// DSM lists groups with name and description only; the gid comes
		// from get.
		listed := make([]map[string]any, 0, len(f.Groups))
		for _, g := range f.Groups {
			listed = append(listed, pick(g, "name", "description"))
		}

		replyOK(w, map[string]any{"groups": listed, "total": len(f.Groups), "offset": 0})
	case "get":
		f.readHooks("SYNO.Core.Group.get")

		var names []string
		if err := json.Unmarshal([]byte(rawName), &names); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.Group.get name is not a JSON array of names")
			replyFail(w, 101)
			return
		}

		found := []map[string]any{}
		missing := []map[string]any{}
		for _, name := range names {
			if i := f.groupIndex(name); i >= 0 {
				found = append(found, f.Groups[i])
			} else {
				// DSM lists unknown names under errors.
				missing = append(missing, map[string]any{"code": codeGroupNotFound, "name": name})
			}
		}

		replyOK(w, map[string]any{"groups": found, "errors": missing})
	case "create":
		name, ok := decodeString(rawName)
		if !ok {
			f.t.Errorf("dsmfake: SYNO.Core.Group.create name is not a JSON string")
			replyFail(w, 101)
			return
		}

		if f.groupIndex(name) >= 0 {
			replyFail(w, codeGroupExists)
			return
		}

		description, _ := decodeString(rawDescription)
		f.nextGID++
		gid := 65536 + f.nextGID
		f.Groups = append(f.Groups, map[string]any{"name": name, "gid": gid, "description": description})
		replyOK(w, map[string]any{"gid": gid, "name": name})
	case "set":
		name, ok := decodeString(rawName)
		if !ok {
			f.t.Errorf("dsmfake: SYNO.Core.Group.set name is not a JSON string")
			replyFail(w, 101)
			return
		}

		i := f.groupIndex(name)
		if i < 0 {
			replyFail(w, codeGroupNotFound)
			return
		}

		description, _ := decodeString(rawDescription)
		f.Groups[i]["description"] = description
		replyOK(w, map[string]any{"gid": f.Groups[i]["gid"], "name": name})
	case "delete":
		var names []string
		if err := json.Unmarshal([]byte(rawName), &names); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.Group.delete name is not a JSON array of names")
			replyFail(w, 101)
			return
		}

		for _, name := range names {
			i := f.groupIndex(name)
			if i < 0 {
				replyFail(w, codeGroupNotFound)
				return
			}

			f.deleteGroup(i)
		}

		replyOK(w, map[string]any{})
	}
}

// RemoveGroup removes a group as if someone deleted it in DSM.
func (f *Fake) RemoveGroup(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if i := f.groupIndex(name); i >= 0 {
		f.deleteGroup(i)
	}
}

// ReplaceGroup deletes a group and creates another under the same name, as
// someone working in DSM would: a new gid, no members, and nothing DSM drops
// with a deleted group.
func (f *Fake) ReplaceGroup(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.replaceGroup(name)
}

// replaceGroup is ReplaceGroup. Callers hold f.mu.
func (f *Fake) replaceGroup(name string) {
	if i := f.groupIndex(name); i >= 0 {
		f.nextGID++
		f.Groups[i]["gid"] = 65536 + f.nextGID
		f.dropPrincipal("group", name)
	}
}

// deleteGroup deletes the group at index i, with what DSM drops with it.
// Callers hold f.mu.
func (f *Fake) deleteGroup(i int) {
	name, _ := f.Groups[i]["name"].(string)

	f.Groups = append(f.Groups[:i], f.Groups[i+1:]...)
	f.dropPrincipal("group", name)
}

// SetGroupDescriptionOnRead changes a group's description right before the nth
// group get from now answers.
func (f *Fake) SetGroupDescriptionOnRead(nth int, name, description string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.Group.get", nth, func() {
		if i := f.groupIndex(name); i >= 0 {
			f.Groups[i]["description"] = description
		}
	})
}

// Group returns a copy of the named group, or nil.
func (f *Fake) Group(name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	if i := f.groupIndex(name); i >= 0 {
		return pick(f.Groups[i], "name", "gid", "description")
	}

	return nil
}

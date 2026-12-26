package dsmfake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Codes DSM answers SYNO.Core.Share with.
const (
	codeShareNotFound = 402
	codeShareNoVolume = 403
	codeShareRefused  = 3300
	codeShareExists   = 3301
)

// share serves SYNO.Core.Share writes the way DSM answers them. A new shared
// folder starts with administrators read_write, and a deleted one takes its
// files and permissions with it. Callers hold f.mu.
func (f *Fake) share(w http.ResponseWriter, method string, form url.Values) {
	index := func(name string) int {
		for i, sh := range f.Shares {
			if sh["name"] == name {
				return i
			}
		}

		return -1
	}

	if method == "delete" {
		var names []string
		if err := json.Unmarshal([]byte(form.Get("name")), &names); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.Share.delete name is not a JSON array of names")
			replyFail(w, 101)
			return
		}

		for _, name := range names {
			i := index(name)
			if i < 0 {
				replyFail(w, codeShareNotFound)
				return
			}

			f.Shares = append(f.Shares[:i], f.Shares[i+1:]...)
			delete(f.perms, name)

			for p := range f.fs {
				if strings.HasPrefix(p, "/"+name+"/") {
					delete(f.fs, p)
				}
			}
		}

		replyOK(w, nil)
		return
	}

	var name string
	if err := json.Unmarshal([]byte(form.Get("name")), &name); err != nil {
		f.t.Errorf("dsmfake: SYNO.Core.Share.%s name is not a JSON string", method)
	}

	var info struct {
		Name                *string `json:"name"`
		VolPath             *string `json:"vol_path"`
		Desc                *string `json:"desc"`
		Hidden              *bool   `json:"hidden"`
		RecycleBin          *bool   `json:"enable_recycle_bin"`
		RecycleBinAdminOnly *bool   `json:"recycle_bin_admin_only"`
		HideUnreadable      *bool   `json:"hide_unreadable"`
		CopyOnWrite         *bool   `json:"enable_share_cow"`
		Compression         *bool   `json:"enable_share_compress"`
		Quota               *int64  `json:"share_quota"`
	}
	if err := json.Unmarshal([]byte(form.Get("shareinfo")), &info); err != nil {
		f.t.Errorf("dsmfake: SYNO.Core.Share.%s shareinfo is not a JSON object", method)
		replyFail(w, 101)
		return
	}

	// A different shareinfo name renames the share, and the write guard only
	// checks the name parameter.
	if info.Name == nil || *info.Name != name {
		f.t.Errorf("dsmfake: SYNO.Core.Share.%s shareinfo name differs from the name parameter", method)
	}

	// DSM refuses a set without vol_path, and keeps every field a set
	// leaves out. The provider sends every managed field on create.
	if info.VolPath == nil {
		replyFail(w, codeShareNoVolume)
		return
	}

	if method == "create" && (info.Desc == nil || info.Hidden == nil || info.RecycleBin == nil || info.RecycleBinAdminOnly == nil) {
		f.t.Errorf("dsmfake: SYNO.Core.Share.create shareinfo lacks a managed field")
		replyFail(w, 101)
		return
	}

	if info.Desc != nil && len([]rune(*info.Desc)) > 64 {
		replyFail(w, codeShareRefused)
		return
	}

	// DSM refuses a shared folder on a volume it does not have, and
	// compression without copy-on-write, with its generic refusal.
	if f.volume(*info.VolPath) == nil {
		replyFail(w, codeShareRefused)
		return
	}

	cow := info.CopyOnWrite
	if i := index(name); method == "set" && i >= 0 && cow == nil {
		if v, ok := f.Shares[i]["enable_share_cow"].(bool); ok {
			cow = &v
		}
	}

	if info.Compression != nil && *info.Compression && cow != nil && !*cow {
		replyFail(w, codeShareRefused)
		return
	}

	values := map[string]any{"vol_path": *info.VolPath}
	if info.Desc != nil {
		values["desc"] = *info.Desc
	}

	if info.Hidden != nil {
		values["hidden"] = *info.Hidden
	}

	if info.RecycleBin != nil {
		values["enable_recycle_bin"] = *info.RecycleBin
	}

	if info.RecycleBinAdminOnly != nil {
		values["recycle_bin_admin_only"] = *info.RecycleBinAdminOnly
	}

	if info.HideUnreadable != nil {
		values["hide_unreadable"] = *info.HideUnreadable
	}

	if info.CopyOnWrite != nil {
		values["enable_share_cow"] = *info.CopyOnWrite
	}

	if info.Compression != nil {
		values["enable_share_compress"] = *info.Compression
	}

	if info.Quota != nil {
		values["quota_value"] = *info.Quota
	}

	// A change of copy-on-write or compression runs as a background task:
	// the reply names it.
	reply := map[string]any{"name": name}
	if method == "set" && (info.CopyOnWrite != nil || info.Compression != nil) {
		f.nextShare++
		reply["task_id"] = fmt.Sprintf("@administrators/sharemove%04d", f.nextShare)
	}

	switch method {
	case "create":
		if index(name) >= 0 {
			replyFail(w, codeShareExists)
			return
		}

		f.nextShare++
		sh := newShare(name, fmt.Sprintf("uuid-%04d", f.nextShare))
		for k, v := range values {
			sh[k] = v
		}

		f.Shares = append(f.Shares, sh)
		f.perms[name] = map[string]map[string]string{"local_group": {"administrators": "read_write"}}
		replyOK(w, map[string]any{"name": name})
	case "set":
		i := index(name)
		if i < 0 {
			replyFail(w, codeShareNotFound)
			return
		}

		for k, v := range values {
			f.Shares[i][k] = v
		}

		if reads := familyState(f, "shares", newShareState).applying[name]; reads > 0 {
			f.Shares[i]["is_applying_settings"] = true
			f.Shares[i]["task_id"] = reply["task_id"]
		}

		replyOK(w, reply)
	}
}

// RemoveShare removes a shared folder as if it vanished from DSM, for example
// with its volume unmounted, and returns it so a test can bring it back with
// AddShare. Its files and permissions stay.
func (f *Fake) RemoveShare(name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	for i, sh := range f.Shares {
		if sh["name"] == name {
			f.Shares = append(f.Shares[:i], f.Shares[i+1:]...)
			return sh
		}
	}

	return nil
}

// AddShare adds a shared folder, as if it appeared in DSM.
func (f *Fake) AddShare(sh map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.Shares = append(f.Shares, sh)
}

// ReplaceShare gives a shared folder a new UUID, as if it was deleted and
// recreated under the same name.
func (f *Fake) ReplaceShare(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, sh := range f.Shares {
		if sh["name"] == name {
			f.nextShare++
			sh["uuid"] = fmt.Sprintf("uuid-%04d", f.nextShare)
		}
	}
}

// Share returns a copy of the named shared folder, or nil.
func (f *Fake) Share(name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, sh := range f.Shares {
		if sh["name"] == name {
			return pick(sh, "name", "uuid", "vol_path", "desc", "hidden", "enable_recycle_bin", "recycle_bin_admin_only",
				"hide_unreadable", "enable_share_cow", "enable_share_compress", "quota_value")
		}
	}

	return nil
}

// newShare is a shared folder as DSM 7.4.1 creates one on a btrfs volume:
// copy-on-write on, no compression, no quota, not encrypted, in ACL mode.
func newShare(name, uuid string) map[string]any {
	return map[string]any{
		"name": name, "uuid": uuid, "is_usb_share": false,
		"hide_unreadable": false, "enable_share_cow": true, "enable_share_compress": false,
		"quota_value": int64(0), "share_quota_used": 0.00390625, "share_quota_status": "v2",
		"encryption": 0, "is_aclmode": true,
		"is_missing_share": false, "is_offline_share": false, "is_cold_storage_share": false,
		"is_share_moving": false, "is_applying_settings": false, "task_id": "",
		"worm_subvol_mode": "normal",
	}
}

// shareState is what the fake keeps about shared folders beyond Shares.
type shareState struct {
	// applying counts, per shared folder, the list reads that still show a
	// background task after a set.
	applying map[string]int
}

func newShareState() *shareState {
	return &shareState{applying: map[string]int{}}
}

// shareListKeys maps each additional key of SYNO.Core.Share list to the
// fields DSM 7.4.1 returns for it. The include_* keys return no field.
var shareListKeys = map[string][]string{
	"hidden":                {"hidden"},
	"recyclebin":            {"enable_recycle_bin", "recycle_bin_admin_only"},
	"advance_setting":       {"hide_unreadable"},
	"share_quota":           {"quota_value", "share_quota_used", "share_quota_status"},
	"enable_share_cow":      {"enable_share_cow"},
	"enable_share_compress": {"enable_share_compress"},
	"encryption":            {"encryption"},
	"is_aclmode":            {"is_aclmode"},
	"is_missing_share":      {"is_missing_share"},
	"is_offline_share":      {"is_offline_share"},
	"is_cold_storage_share": {"is_cold_storage_share"},
	"is_share_moving":       {"is_share_moving", "is_applying_settings", "task_id"},
	"load_worm_attr":        {"worm_subvol_mode"},

	"include_missing_share": nil, "include_offline_share": nil, "include_cold_storage_share": nil, "include_worm_share": nil,
}

// shareList serves SYNO.Core.Share list. Callers hold f.mu.
func (f *Fake) shareList(w http.ResponseWriter, form url.Values) {
	if form.Get("shareType") != `"all"` {
		f.t.Errorf(`dsmfake: SYNO.Core.Share.list shareType = %q, want "all" as JSON`, form.Get("shareType"))
	}

	var additional []string
	if raw := form.Get("additional"); raw != "" && json.Unmarshal([]byte(raw), &additional) != nil {
		f.t.Errorf("dsmfake: SYNO.Core.Share.list additional is not a JSON array of names")
	}

	keys := []string{"name", "vol_path", "desc", "uuid", "is_usb_share"}
	for _, a := range additional {
		fields, ok := shareListKeys[a]
		if !ok {
			f.t.Errorf("dsmfake: SYNO.Core.Share.list additional %q is not one the provider was recorded sending", a)
		}

		keys = append(keys, fields...)
	}

	state := familyState(f, "shares", newShareState)

	listed := make([]map[string]any, 0, len(f.Shares))
	for _, sh := range f.Shares {
		listed = append(listed, pick(sh, keys...))

		name, _ := sh["name"].(string)
		if sh["is_applying_settings"] == true && state.applying[name] > 0 {
			state.applying[name]--
			if state.applying[name] == 0 {
				sh["is_applying_settings"] = false
				sh["task_id"] = ""
			}
		}
	}

	replyOK(w, map[string]any{"shares": listed, "total": len(f.Shares)})
}

// ShareApplying makes the next set of a shared folder show a background task
// for the given number of list reads, as DSM does while it applies a
// copy-on-write or compression change. A create never shows one.
func (f *Fake) ShareApplying(name string, reads int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "shares", newShareState).applying[name] = reads
}

// SetShareField sets one field of a shared folder, as a change made in DSM.
func (f *Fake) SetShareField(name, key string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, sh := range f.Shares {
		if sh["name"] == name {
			sh[key] = value
		}
	}
}

package dsmfake

import (
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"time"
)

// File Station sharing links, as DSM 7.4.1 keeps them: an id that is also the
// last segment of the link's URL, settings that create takes in one call, an
// edit that resets the dates and access limit it is not given, and a list
// whose total counts every link. A password stays stored when the link is
// switched to another protection, and comes back with password protection.

const linkTime = "2006-01-02 15:04:05"

// sharing serves SYNO.FileStation.Sharing. Callers hold f.mu.
func (f *Fake) sharing(w http.ResponseWriter, key string, form url.Values) {
	x := f.fsx()

	switch key {
	case "SYNO.FileStation.Sharing.list":
		if _, filtered := form["filter_type"]; filtered {
			f.t.Errorf("dsmfake: Sharing.list with filter_type; its total then counts links it does not return")
		}

		links := make([]map[string]any, 0, len(x.links))
		for _, l := range x.links {
			links = append(links, f.linkView(l))
		}

		replyOK(w, map[string]any{"links": links, "offset": 0, "total": len(links)})
	case "SYNO.FileStation.Sharing.create":
		paths, ok := jsonValue[[]string](form, "path")
		if !ok || len(paths) != 1 {
			replyFail(w, 400)
			return
		}

		n, found := f.node(paths[0])
		if !found {
			code := codeFileNotFound
			if f.inShare(paths[0]) {
				code = codeNoPrivilege
			}

			replyFail(w, code)

			return
		}

		l := f.addLink(paths[0], n.dir, form)

		replyOK(w, map[string]any{"has_folder": n.dir, "links": []map[string]any{f.linkView(l)}})
	case "SYNO.FileStation.Sharing.edit":
		ids, ok := jsonValue[[]string](form, "id")
		if !ok || len(ids) == 0 {
			replyFail(w, 400)
			return
		}

		// DSM answers success for an id it does not have.
		for _, l := range x.links {
			if slices.Contains(ids, l["id"].(string)) {
				f.applyLink(l, form)
			}
		}

		replyOK(w, nil)
	case "SYNO.FileStation.Sharing.delete":
		ids, ok := jsonValue[[]string](form, "id")
		if !ok || len(ids) == 0 {
			replyFail(w, 400)
			return
		}

		for _, id := range ids {
			i := slices.IndexFunc(x.links, func(l map[string]any) bool { return l["id"] == id })
			if i < 0 {
				replyFailIDs(w, codeSharingNoSuch, id)
				return
			}

			x.links = slices.Delete(x.links, i, i+1)
			delete(x.passwords, id)
		}

		replyOK(w, nil)
	}
}

// addLink makes a link to p with form's settings. Callers hold f.mu.
func (f *Fake) addLink(p string, isFolder bool, form url.Values) map[string]any {
	x := f.fsx()
	x.nextLink++

	l := map[string]any{
		"id": "fakeLink" + strconv.Itoa(x.nextLink), "path": p, "isFolder": isFolder,
		"protect_type": "none", "protect_users": []string{}, "protect_groups": []string{},
	}
	f.applyLink(l, form)
	x.links = append(x.links, l)

	return l
}

// applyLink writes a create's or edit's settings into l: protection kept
// when not given, dates and access limit reset. Callers hold f.mu.
func (f *Fake) applyLink(l map[string]any, form url.Values) {
	if v, ok := jsonValue[string](form, "protect_type"); ok {
		l["protect_type"] = v
	}

	// DSM ignores an empty list: the accounts stay (seen on DSM 7.4.1 for
	// both lists of an account-protected link; that they stay through a
	// change to another protection follows, but was not seen).
	for _, key := range []string{"protect_users", "protect_groups"} {
		if v, ok := jsonValue[[]string](form, key); ok && len(v) > 0 {
			l[key] = v
		}
	}

	if _, ok := form["expire_at"]; ok {
		f.neverSent("Sharing with expire_at; the provider sends date_expired")
	}

	date := func(key string) string {
		v, _ := jsonValue[string](form, key)
		return v
	}

	l["date_available"], l["date_expired"] = date("date_available"), date("date_expired")
	// DSM turns a limit it cannot hold into none.
	times, _ := jsonValue[int](form, "expire_times")
	if times > 9999 {
		times = 0
	}

	l["expire_times"] = times

	if pw, ok := jsonValue[string](form, "password"); ok {
		f.fsx().passwords[l["id"].(string)] = pw
	}
}

// linkView is a link as DSM lists it. Callers hold f.mu.
func (f *Fake) linkView(l map[string]any) map[string]any {
	id := l["id"].(string)
	isFolder := l["isFolder"].(bool)

	status := "valid"
	now := time.Now().Format(linkTime)

	switch from, until := l["date_available"].(string), l["date_expired"].(string); {
	case from != "" && from > now:
		status = "inactive"
	case until != "" && until < now:
		status = "expired"
	}

	if _, found := f.node(l["path"].(string)); !found {
		status = "broken"
	}

	return map[string]any{
		"app":            map[string]any{"enable_upload": false, "is_folder": isFolder},
		"date_available": l["date_available"], "date_expired": l["date_expired"], "enable_upload": false,
		"expire_times": l["expire_times"], "has_password": l["protect_type"] == "password" && f.fsx().passwords[id] != "",
		"id": id, "isFolder": isFolder, "limit_size": 0, "link_owner": f.Username, "name": path.Base(l["path"].(string)),
		"path": l["path"], "project_name": "SYNO.SDS.App.FileStation3.Instance",
		"protect_groups": l["protect_groups"], "protect_type": l["protect_type"], "protect_users": l["protect_users"],
		"qrcode": "data:image/png;base64,", "request_info": "", "request_name": "", "status": status, "uid": 1026,
		"url": f.URL() + "/sharing/" + id,
	}
}

// LinkCount returns how many sharing links DSM has.
func (f *Fake) LinkCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.fsx().links)
}

// LinkPassword reports whether the link id's password is password. It
// compares and never returns the password.
func (f *Fake) LinkPassword(id, password string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.fsx().passwords[id] == password
}

// LinkIDs returns the ids of every sharing link, in creation order.
func (f *Fake) LinkIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []string
	for _, l := range f.fsx().links {
		out = append(out, l["id"].(string))
	}

	return out
}

// RemoveLink deletes the link id, as someone working in DSM would.
func (f *Fake) RemoveLink(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	x := f.fsx()
	x.links = slices.DeleteFunc(x.links, func(l map[string]any) bool { return l["id"] == id })
}

// AddLink adds an unprotected sharing link to p, as someone working in DSM
// would.
func (f *Fake) AddLink(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n, found := f.node(p)
	if !found {
		f.t.Fatalf("dsmfake: nothing to share at %s", p)
	}

	f.addLink(p, n.dir, url.Values{})
}

// SetLinkProtection changes the link id's protection, as an edit in DSM
// would.
func (f *Fake) SetLinkProtection(id, protect string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, l := range f.fsx().links {
		if l["id"] == id {
			l["protect_type"] = protect
		}
	}
}

// LinkAccounts returns the users and groups the link id lists.
func (f *Fake) LinkAccounts(id string) (users, groups []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, l := range f.fsx().links {
		if l["id"] == id {
			users, _ = l["protect_users"].([]string)
			groups, _ = l["protect_groups"].([]string)
		}
	}

	return users, groups
}

// SetLinkGroups sets the groups the link id lists, as an edit in DSM would.
func (f *Fake) SetLinkGroups(id string, groups []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, l := range f.fsx().links {
		if l["id"] == id {
			l["protect_groups"] = groups
		}
	}
}

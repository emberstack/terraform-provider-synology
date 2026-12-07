package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
)

// Identity: SYNO.Core.User get, SYNO.Core.User.PasswordExpiry get and group
// membership (SYNO.Core.Group.Member). Membership is kept apart from the user
// and group maps; "users" holds every user. Deleting a user or group drops
// what DSM drops with it (dropPrincipal), so one created again under the
// same name starts with nothing.

type identityState struct {
	// hooks change DSM's state right before a read answers, as someone
	// working in DSM between Terraform's plan and its apply.
	hooks []*readHook

	expiryEnabled bool
	// members holds explicit membership: group, then user names.
	members map[string]map[string]bool
}

func init() {
	register(map[string]API{
		"SYNO.Core.User":                {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.User.PasswordExpiry": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Group.Member":        {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch {
		case key == "SYNO.Core.User.get":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.userGet(w, form)
		case key == "SYNO.Core.User.PasswordExpiry.get":
			f.mu.Lock()
			defer f.mu.Unlock()
			replyOK(w, map[string]any{
				"password_expire_enable": f.identity().expiryEnabled, "allow_reset_after_expired": true, "enable_login_prompt": false,
				"enable_mail_notification": false, "mail_notification_days": "", "min_age_enable": false,
			})
		case strings.HasPrefix(key, "SYNO.Core.Group.Member."):
			f.mu.Lock()
			defer f.mu.Unlock()
			f.groupMember(w, method, form)
		default:
			return false
		}

		return true
	})
}

type readHook struct {
	key  string
	left int
	run  func()
}

// onRead runs change, holding f.mu, right before the nth read of key from now
// answers. Callers hold f.mu.
func (f *Fake) onRead(key string, nth int, change func()) {
	f.identity().hooks = append(f.identity().hooks, &readHook{key: key, left: nth, run: change})
}

// readHooks runs the hooks due at this read of key. Callers hold f.mu.
func (f *Fake) readHooks(key string) {
	for _, h := range f.identity().hooks {
		if h.key != key || h.left <= 0 {
			continue
		}

		h.left--
		if h.left == 0 {
			h.run()
		}
	}
}

// dropPrincipal forgets what DSM drops when it deletes a user (typ "user")
// or a group (typ "group"): delegated roles, speed limits, application
// rules and group membership, and a user's rsync account. Verified on DSM
// 7.4.1 by deleting a user or group and creating it again under the same
// name: the new one holds none of them. Callers hold f.mu.
func (f *Fake) dropPrincipal(typ, name string) {
	delete(f.delegation().roles, typ+":"+name)

	owner := map[string]string{"user": "local_user", "group": "local_group"}[typ]
	for _, p := range speedLimitProtocols {
		delete(f.speedLimits().rows, owner+"|"+name+"|"+p)
	}

	state := f.appPriv()
	state.rules = slices.DeleteFunc(state.rules, func(r appRule) bool { return r.Type == typ && r.Name == name })

	members := f.identity().members

	switch typ {
	case "user":
		for _, set := range members {
			delete(set, name)
		}

		s := f.fileServices()
		s.accounts = slices.DeleteFunc(s.accounts, func(a map[string]any) bool { return a["name"] == name })
	case "group":
		delete(members, name)
	}
}

// identity returns the identity state. Callers hold f.mu.
func (f *Fake) identity() *identityState {
	return familyState(f, "identity", func() *identityState {
		return &identityState{members: map[string]map[string]bool{
			"administrators": {"admin": true, f.Username: true},
		}}
	})
}

// userIndex returns the index of the user named name, or -1. Callers hold
// f.mu.
func (f *Fake) userIndex(name string) int {
	for i, u := range f.Users {
		if u["name"] == name {
			return i
		}
	}

	return -1
}

// groupIndex returns the index of the group named name, or -1. Callers hold
// f.mu.
func (f *Fake) groupIndex(name string) int {
	for i, g := range f.Groups {
		if g["name"] == name {
			return i
		}
	}

	return -1
}

// groupMembers returns the users in group, sorted. Callers hold f.mu.
func (f *Fake) groupMembers(group string) []string {
	var names []string

	for _, u := range f.Users {
		name, _ := u["name"].(string)
		if group == "users" || f.identity().members[group][name] {
			names = append(names, name)
		}
	}

	sort.Strings(names)

	return names
}

// memberOf returns the groups of user, "users" included. Callers hold f.mu.
func (f *Fake) memberOf(user string) []string {
	groups := []string{}

	for _, g := range f.Groups {
		name, _ := g["name"].(string)
		if name == "users" || f.identity().members[name][user] {
			groups = append(groups, name)
		}
	}

	return groups
}

// userGet serves SYNO.Core.User get: one user by name, matched
// case-insensitively, with the additional keys asked for; 3106 for a name
// DSM does not have and for the keys get does not offer. Callers hold f.mu.
func (f *Fake) userGet(w http.ResponseWriter, form url.Values) {
	var names []string

	raw := form.Get("name")
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		var one string
		if err := json.Unmarshal([]byte(raw), &one); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.User.get name is neither a JSON string nor an array")
			replyFail(w, 101)
			return
		}

		names = []string{one}
	}

	var additional []string
	if a := form.Get("additional"); a != "" && json.Unmarshal([]byte(a), &additional) != nil {
		f.t.Errorf("dsmfake: SYNO.Core.User.get additional is not a JSON array of names")
	}

	if slices.Contains(additional, "uid") || slices.Contains(additional, "2fa_status") {
		replyFail(w, codeUserNotFound)
		return
	}

	users := []map[string]any{}

	for _, name := range names {
		var found map[string]any

		for _, u := range f.Users {
			if n, _ := u["name"].(string); strings.EqualFold(n, name) {
				found = u
			}
		}

		if found == nil {
			replyFail(w, codeUserNotFound)
			return
		}

		view := userView(found)
		out := map[string]any{"name": view["name"], "uid": view["uid"]}

		for _, key := range additional {
			switch key {
			case "description", "email", "expired", "cannot_chg_passwd", "passwd_never_expire":
				out[key] = view[key]
			case "password_last_change":
				out[key] = 20000
			case "is_password_pending":
				out[key] = false
			case "member_of":
				out[key] = f.memberOf(view["name"].(string))
			}
		}

		users = append(users, out)
	}

	replyOK(w, map[string]any{"users": users})
}

// groupMember serves SYNO.Core.Group.Member list and change. Callers hold
// f.mu.
func (f *Fake) groupMember(w http.ResponseWriter, method string, form url.Values) {
	var group string
	if err := json.Unmarshal([]byte(form.Get("group")), &group); err != nil {
		f.t.Errorf("dsmfake: SYNO.Core.Group.Member.%s group is not a JSON string", method)
		replyFail(w, 101)
		return
	}

	if f.groupIndex(group) < 0 {
		replyFail(w, codeGroupNotFound)
		return
	}

	switch method {
	case "list":
		f.readHooks("SYNO.Core.Group.Member.list")

		if form.Get("ingroup") != "true" {
			f.t.Errorf("dsmfake: SYNO.Core.Group.Member.list without ingroup=true")
		}

		listed := []map[string]any{}
		for _, name := range f.groupMembers(group) {
			u := f.Users[f.userIndex(name)]
			listed = append(listed, map[string]any{"name": name, "uid": u["uid"], "description": u["description"]})
		}

		replyOK(w, map[string]any{"users": listed, "total": len(listed), "offset": 0})
	case "change":
		var add, remove []string
		if json.Unmarshal([]byte(form.Get("add_member")), &add) != nil || json.Unmarshal([]byte(form.Get("remove_member")), &remove) != nil {
			f.t.Errorf("dsmfake: SYNO.Core.Group.Member.change add_member and remove_member must be JSON arrays")
			replyFail(w, 101)
			return
		}

		members := f.identity().members
		if members[group] == nil {
			members[group] = map[string]bool{}
		}

		// DSM ignores names that are no user.
		for _, name := range add {
			if f.userIndex(name) >= 0 {
				members[group][name] = true
			}
		}

		for _, name := range remove {
			delete(members[group], name)
		}

		replyOK(w, map[string]any{})
	default:
		replyFail(w, 103)
	}
}

// SetPasswordExpiry turns DSM's password expiry on or off.
func (f *Fake) SetPasswordExpiry(enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.identity().expiryEnabled = enabled
}

// SetMembers makes names the explicit members of group, as an administrator
// would in DSM.
func (f *Fake) SetMembers(group string, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.setMembers(group, names)
}

// setMembers makes names the explicit members of group. Callers hold f.mu.
func (f *Fake) setMembers(group string, names []string) {
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}

	f.identity().members[group] = set
}

// Members returns the users in group, sorted.
func (f *Fake) Members(group string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.groupMembers(group)
}

// SetMembersOnRead makes names the explicit members of group right before
// the nth members list from now answers: plan reads once, and apply reads
// again, so 2 lands between them.
func (f *Fake) SetMembersOnRead(nth int, group string, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.Group.Member.list", nth, func() { f.setMembers(group, names) })
}

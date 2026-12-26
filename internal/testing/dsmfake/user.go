package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Codes DSM answers SYNO.Core.User with.
const (
	codeUserDeleteNotFound = 3101
	codeUserNotFound       = 3106
	codeUserExists         = 3107
)

// user serves SYNO.Core.User the way DSM answers it. Passwords are kept apart
// from the user maps, so a list can never return one. Callers hold f.mu.
func (f *Fake) user(w http.ResponseWriter, method string, form url.Values) {
	// str decodes a JSON string parameter; present is false when the key is
	// absent.
	str := func(key string) (value string, present bool) {
		raw, ok := form[key]
		if !ok {
			return "", false
		}

		if err := json.Unmarshal([]byte(raw[0]), &value); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.User.%s %s is not a JSON string", method, key)
		}

		return value, true
	}

	for _, key := range []string{"send_password", "notify_by_email"} {
		if _, ok := form[key]; ok {
			f.neverSent("SYNO.Core.User.%s asks DSM to mail the user (%s)", method, key)
		}
	}

	switch method {
	case "list":
		f.readHooks("SYNO.Core.User.list")

		var additional []string
		if raw := form.Get("additional"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &additional); err != nil {
				f.t.Errorf("dsmfake: SYNO.Core.User.list additional is not a JSON array of names")
			}
		}

		// DSM's list ignores the keys only get returns.
		keys := []string{"name"}
		for _, a := range additional {
			switch a {
			case "uid", "description", "email", "expired", "passwd_never_expire", "2fa_status":
				keys = append(keys, a)
			}
		}

		listed := make([]map[string]any, 0, len(f.Users))
		for _, u := range f.Users {
			listed = append(listed, pick(userView(u), keys...))
		}

		replyOK(w, map[string]any{"users": listed, "total": len(f.Users), "offset": 0})
	case "get":
		f.userGet(w, form)
	case "create":
		name, _ := str("name")
		password, ok := str("password")
		if !ok {
			f.t.Errorf("dsmfake: SYNO.Core.User.create without a password")
		}

		if f.userIndex(name) >= 0 {
			replyFail(w, codeUserExists)
			return
		}

		description, _ := str("description")
		email, _ := str("email")
		f.nextUID++
		uid := 1025 + f.nextUID
		u := map[string]any{"name": name, "uid": uid, "description": description, "email": email, "expired": "normal"}
		f.Users = append(f.Users, u)
		f.passwords[name] = password
		f.userFlags(method, form, u)
		replyOK(w, map[string]any{"name": name, "uid": uid})
	case "set":
		name, _ := str("name")
		i := f.userIndex(name)
		if i < 0 {
			replyFail(w, codeUserNotFound)
			return
		}

		if v, ok := str("description"); ok {
			f.Users[i]["description"] = v
		}

		if v, ok := str("email"); ok {
			f.Users[i]["email"] = v
		}

		f.userFlags(method, form, f.Users[i])

		reply := map[string]any{"name": name, "uid": f.Users[i]["uid"]}
		if v, ok := str("password"); ok {
			f.passwords[name] = v
			reply["password_last_change"] = 20000

			// The account the provider signs in with. Its sessions stay: what
			// DSM does with them is not recorded.
			if name == f.Username {
				f.Password = v
			}
		}

		replyOK(w, reply)
	case "delete":
		name, _ := str("name")
		i := f.userIndex(name)
		if i < 0 {
			replyFail(w, codeUserDeleteNotFound)
			return
		}

		f.deleteUser(i)
		// DSM answers a successful delete with an errors list too.
		replyOK(w, map[string]any{"errors": []int{3102}})
	}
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

// RemoveUser removes a user as if someone deleted it in DSM.
func (f *Fake) RemoveUser(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if i := f.userIndex(name); i >= 0 {
		f.deleteUser(i)
	}
}

// ReplaceUser deletes a user and creates another under the same name, as
// someone working in DSM would: a new uid, and nothing DSM drops with a
// deleted user.
func (f *Fake) ReplaceUser(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.replaceUser(name)
}

// ReplaceUserOnRead replaces a user right before the nth user list from now
// answers: plan reads once, and apply reads again, so 2 lands between them.
func (f *Fake) ReplaceUserOnRead(nth int, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.User.list", nth, func() { f.replaceUser(name) })
}

// replaceUser is ReplaceUser. Callers hold f.mu.
func (f *Fake) replaceUser(name string) {
	if i := f.userIndex(name); i >= 0 {
		f.nextUID++
		f.Users[i]["uid"] = 1025 + f.nextUID
		f.dropPrincipal("user", name)
	}
}

// deleteUser deletes the user at index i, with what DSM drops with it.
// Callers hold f.mu.
func (f *Fake) deleteUser(i int) {
	name, _ := f.Users[i]["name"].(string)

	f.Users = append(f.Users[:i], f.Users[i+1:]...)
	delete(f.passwords, name)
	f.dropPrincipal("user", name)
}

// User returns a copy of the named user, without its password, or nil.
func (f *Fake) User(name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	if i := f.userIndex(name); i >= 0 {
		return pick(userView(f.Users[i]), "name", "uid", "description", "email", "expired", "cannot_chg_passwd", "passwd_never_expire", "2fa_status")
	}

	return nil
}

// UserPassword reports whether the named user's password is password.
// It never returns the stored value, so a failing test cannot print it.
func (f *Fake) UserPassword(name, password string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	stored, ok := f.passwords[name]

	return ok && stored == password
}

// SetUserPassword gives an existing user a password, for users a test seeds
// through Users.
func (f *Fake) SetUserPassword(name, password string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.passwords[name] = password
}

// userView is a user with the account settings DSM always has, at their
// defaults where the fake never stored one.
func userView(u map[string]any) map[string]any {
	v := pick(u, "name", "uid", "description", "email", "expired", "cannot_chg_passwd", "passwd_never_expire", "2fa_status")
	for key, value := range map[string]any{"expired": "normal", "cannot_chg_passwd": false, "passwd_never_expire": true, "2fa_status": false} {
		if _, ok := v[key]; !ok {
			v[key] = value
		}
	}

	return v
}

// userFlags stores the account settings a create or set carries, as DSM
// does: an expired value it cannot read and passwd_never_expire false while
// password expiry is off change nothing. Callers hold f.mu.
func (f *Fake) userFlags(method string, form url.Values, u map[string]any) {
	if raw, ok := form["expired"]; ok {
		var v string
		if err := json.Unmarshal([]byte(raw[0]), &v); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.User.%s expired is not a JSON string", method)
		}

		if v == "normal" || v == "now" || expiryDate.MatchString(v) {
			u["expired"] = v
		}
	}

	for _, key := range []string{"cannot_chg_passwd", "passwd_never_expire"} {
		raw, ok := form[key]
		if !ok {
			continue
		}

		var v bool
		if err := json.Unmarshal([]byte(raw[0]), &v); err != nil {
			f.t.Errorf("dsmfake: SYNO.Core.User.%s %s is not a JSON boolean", method, key)
			continue
		}

		if key == "passwd_never_expire" && !v && !f.identity().expiryEnabled {
			continue
		}

		u[key] = v
	}
}

// expiryDate is DSM's date form for expired, "Y/n/j".
var expiryDate = regexp.MustCompile(`^[0-9]{4}/[1-9][0-9]?/[1-9][0-9]?$`)

// SetUserFlag changes an account setting of a user, as an administrator
// would in DSM: "expired", "cannot_chg_passwd", "passwd_never_expire" or
// "2fa_status".
func (f *Fake) SetUserFlag(name, key string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.setUserFlag(name, key, value)
}

// SetUserFlagOnRead is SetUserFlag right before the nth user list from now
// answers.
func (f *Fake) SetUserFlagOnRead(nth int, name, key string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.User.list", nth, func() { f.setUserFlag(name, key, value) })
}

// setUserFlag is SetUserFlag. Callers hold f.mu.
func (f *Fake) setUserFlag(name, key string, value any) {
	if i := f.userIndex(name); i >= 0 {
		f.Users[i][key] = value
	}
}

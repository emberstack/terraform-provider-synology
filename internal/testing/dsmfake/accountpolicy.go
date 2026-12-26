package dsmfake

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
)

// Account policy: SYNO.Core.User.PasswordPolicy (password strength rules) and
// SYNO.Core.User.UsernamePolicy (the user names DSM's UI advises against).
// strong_password starts as a DSM that never had its two exclude_ keys
// written: without them. set wants it empty or with all nine keys. It fails the
// test on set_all_mustchgpwd, inside strong_password or beside it, and on any
// other key beside it that DSM's get does not answer.

var strongPasswordKeys = []string{
	"exclude_username", "mixed_case", "included_numeric_char", "included_special_char", "exclude_common_password",
	"min_length_enable", "min_length", "exclude_history", "history_num",
}

var commonUsernames = []string{"root", "admin", "administrator", "user", "test", "guest", "ftp", "demo"}

type accountPolicyState struct {
	policy map[string]any
}

func init() {
	register(map[string]API{
		"SYNO.Core.User.PasswordPolicy": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.User.UsernamePolicy": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch key {
		case "SYNO.Core.User.UsernamePolicy.list":
			replyOK(w, commonUsernames)
		case "SYNO.Core.User.PasswordPolicy.get", "SYNO.Core.User.PasswordPolicy.set":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.passwordPolicy(w, method, form)
		default:
			return false
		}

		return true
	})
}

func (f *Fake) accountPolicy() *accountPolicyState {
	return familyState(f, "accountpolicy", func() *accountPolicyState {
		return &accountPolicyState{policy: map[string]any{
			"enable_reset_passwd_by_email": false,
			"password_must_change":         false,
			"strong_password": map[string]any{
				"exclude_username": true, "history_num": 0, "included_numeric_char": true, "included_special_char": false,
				"min_length": 8, "min_length_enable": true, "mixed_case": true,
			},
		}}
	})
}

// passwordPolicy serves SYNO.Core.User.PasswordPolicy get and set. Callers
// hold f.mu.
func (f *Fake) passwordPolicy(w http.ResponseWriter, method string, form url.Values) {
	state := f.accountPolicy()

	if method == "get" {
		reply := maps.Clone(state.policy)
		reply["strong_password"] = maps.Clone(state.policy["strong_password"].(map[string]any))
		replyOK(w, reply)
		return
	}

	for key := range form {
		switch key {
		case "api", "version", "method", "_sid", "strong_password", "enable_reset_passwd_by_email", "password_must_change":
		case "set_all_mustchgpwd":
			f.neverSent("SYNO.Core.User.PasswordPolicy.set asks every account to change its password")
		default:
			f.t.Errorf("dsmfake: SYNO.Core.User.PasswordPolicy.set carries the unknown key %s", key)
		}
	}

	if raw, ok := form["strong_password"]; ok {
		var sp map[string]any
		if err := json.Unmarshal([]byte(raw[0]), &sp); err != nil || sp == nil {
			f.t.Errorf("dsmfake: SYNO.Core.User.PasswordPolicy.set strong_password is not a JSON object")
			replyFail(w, 101)
			return
		}

		if _, ok := sp["set_all_mustchgpwd"]; ok {
			f.neverSent("SYNO.Core.User.PasswordPolicy.set asks every account to change its password")
		}

		if len(sp) > 0 {
			for _, key := range strongPasswordKeys {
				if _, ok := sp[key]; !ok {
					replyFail(w, 4203)
					return
				}
			}
		}

		state.policy["strong_password"] = sp
	}

	for _, key := range []string{"enable_reset_passwd_by_email", "password_must_change"} {
		if raw, ok := form[key]; ok {
			var v bool
			if err := json.Unmarshal([]byte(raw[0]), &v); err != nil {
				f.t.Errorf("dsmfake: SYNO.Core.User.PasswordPolicy.set %s is not a JSON boolean", key)
			}

			state.policy[key] = v
		}
	}

	replyOK(w, map[string]any{})
}

// PasswordStrength returns a copy of DSM's strong_password object.
func (f *Fake) PasswordStrength() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return maps.Clone(f.accountPolicy().policy["strong_password"].(map[string]any))
}

// SetPasswordStrength replaces DSM's strong_password object, as an
// administrator would in DSM.
func (f *Fake) SetPasswordStrength(sp map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.accountPolicy().policy["strong_password"] = maps.Clone(sp)
}

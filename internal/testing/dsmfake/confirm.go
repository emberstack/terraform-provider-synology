package dsmfake

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
)

// Password confirmation (SYNO.Core.User.PasswordConfirm auth): the signed-in
// account's password, sent again, buys a token that a following write in the
// same session carries as SynoConfirmPWToken. DSM answers a wrong password
// with 3121 and keeps the session. Tokens are single-use here, which is
// stricter than DSM is known to be.

// ConfirmParam is the parameter a write carries its confirmation token in.
const ConfirmParam = "SynoConfirmPWToken"

const codeWrongConfirmation = 3121

func init() {
	register(map[string]API{
		"SYNO.Core.User.PasswordConfirm": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, _ string, form url.Values) bool {
		if key != "SYNO.Core.User.PasswordConfirm.auth" {
			return false
		}

		f.confirmPassword(w, form)

		return true
	})
}

func (f *Fake) confirmPassword(w http.ResponseWriter, form url.Values) {
	if form.Get("version") != "2" {
		f.t.Errorf("dsmfake: PasswordConfirm auth with version %q; the provider confirms with v2", form.Get("version"))
	}

	var password string
	if err := json.Unmarshal([]byte(form.Get("password")), &password); err != nil {
		f.t.Errorf("dsmfake: PasswordConfirm auth without the password as a JSON string")
		replyFail(w, 400)

		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if password != f.signInPassword() {
		replyFail(w, codeWrongConfirmation)
		return
	}

	b := make([]byte, 16)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)

	sid := form.Get("_sid")
	if f.confirmations == nil {
		f.confirmations = map[string]map[string]bool{}
	}

	if f.confirmations[sid] == nil {
		f.confirmations[sid] = map[string]bool{}
	}

	f.confirmations[sid][token] = true

	replyOK(w, map[string]any{ConfirmParam: token})
}

// Confirmed reports whether r carries a confirmation token its session was
// issued and has not used, and uses it up. Handlers of writes that need a
// confirmation call it.
func (f *Fake) Confirmed(r Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.useConfirmation(r.sid, r.Form.Get(ConfirmParam))
}

// useConfirmation is Confirmed for a family handler, which holds f.mu. value
// is the parameter as sent: JSON text on a JSON-format API, plain text in an
// upload.
func (f *Fake) useConfirmation(sid, value string) bool {
	token := value

	var s string
	if json.Unmarshal([]byte(value), &s) == nil {
		token = s
	}

	if token == "" || !f.confirmations[sid][token] {
		return false
	}

	delete(f.confirmations[sid], token)

	return true
}

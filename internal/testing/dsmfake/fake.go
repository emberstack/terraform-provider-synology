// Package dsmfake is a strict, in-process stand-in for the DSM Web API, served
// over TLS with a self-signed certificate. It answers the methods the provider
// calls with the replies and codes recorded from DSM (internal/dsm/testdata),
// keeps its state in memory, and lets a test change that state the way
// someone working in DSM would.
//
// Strict means it fails the test on anything the provider must never do: a
// method other than POST, any query string, a body that is neither a form nor
// a multipart upload, a form call without the session id in its body or
// without the session's X-SYNO-TOKEN header, an upload without the session in
// the id cookie, or a form parameter on a JSON-format API that is not valid
// JSON text.
//
// There is one file per API family; this one holds the server, sign-in and
// the API list.
package dsmfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"testing"
)

// API is one entry of the fake's SYNO.API.Info reply.
type API struct {
	Path          string `json:"path"`
	MinVersion    int    `json:"minVersion"`
	MaxVersion    int    `json:"maxVersion"`
	RequestFormat string `json:"requestFormat,omitempty"`
}

// DefaultAPIs mirrors the entries DSM 7.4.1 advertises for the APIs the fake
// implements.
func DefaultAPIs() map[string]API {
	apis := map[string]API{
		"SYNO.API.Info":   {Path: "query.cgi", MinVersion: 1, MaxVersion: 1},
		"SYNO.API.Auth":   {Path: "entry.cgi", MinVersion: 1, MaxVersion: 7},
		"SYNO.Core.Share": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.User":  {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Group": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},

		"SYNO.Core.Share.Permission": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}

	for name, api := range fileStationAPIs() {
		apis[name] = api
	}

	for _, fam := range families {
		for name, api := range fam.apis {
			apis[name] = api
		}
	}

	return apis
}

// family is an API family registered by its own file: the API list entries
// it adds and its handler, which reports whether it answered key. Handlers
// take f.mu themselves.
type family struct {
	apis  map[string]API
	serve func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool
	// upload, when set, answers the family's multipart calls the same way.
	upload func(f *Fake, w http.ResponseWriter, key string, up *Upload) bool
}

var families []family

// register adds a family. Family files call it from init.
func register(apis map[string]API, serve func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool) {
	families = append(families, family{apis: apis, serve: serve})
}

// registerUpload adds a family that also takes multipart uploads.
func registerUpload(apis map[string]API, serve func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool,
	upload func(f *Fake, w http.ResponseWriter, key string, up *Upload) bool,
) {
	families = append(families, family{apis: apis, serve: serve, upload: upload})
}

// familyState returns the state a family keeps under key, creating it with
// init on first use. The caller holds f.mu.
func familyState[T any](f *Fake, key string, init func() *T) *T {
	if s, ok := f.state[key].(*T); ok {
		return s
	}

	s := init()
	f.state[key] = s

	return s
}

// Fake is a running fake DSM. Set its exported fields before the code under
// test calls it; the methods may be called at any time.
type Fake struct {
	Server *httptest.Server

	// Username and Password sign in. A password the user table holds for
	// Username, from a user write or SetUserPassword, replaces Password.
	Username string
	Password string

	// APIs is what SYNO.API.Info reports. SetAPI changes an entry.
	APIs map[string]API

	// Shares, Users and Groups are DSM's objects. New seeds the users and
	// groups every DSM has; a test may replace them.
	Shares []map[string]any
	Users  []map[string]any
	Groups []map[string]any

	t         testing.TB
	mu        sync.Mutex
	sessions  map[string]string
	nextID    int
	nextGID   int
	nextUID   int
	nextShare int
	logins    int
	logouts   int
	calls     map[string]int
	lastKeys  map[string][]string
	failOnce  map[string][]int
	failAfter map[string]int
	ignore    map[string]bool
	loseReply map[string]bool
	hooks     []*readHook
	loginCode int
	redirect  string
	passwords map[string]string
	// perms holds explicit permissions: share, then principal type, then
	// name, to access ("read_only", "read_write" or "deny").
	perms      map[string]map[string]map[string]string
	permWrites []string
	custom     map[string]bool
	// fs holds File Station's files and folders below shared folders, by
	// path.
	fs map[string]*fsNode
	// state holds the state of families registered with register, by key.
	state map[string]any
	// extra holds the handlers of APIs a test added with AddAPI.
	extra map[string]Handler
	// confirmations holds the password-confirmation tokens issued and not
	// used yet, by session id.
	confirmations map[string]map[string]bool
}

// New starts a fake DSM that accepts user "tf-test" with password
// "fake-password", with DSM's built-in users and groups.
// It stops when the test ends.
func New(t testing.TB) *Fake {
	t.Helper()

	f := &Fake{
		Username:  "tf-test",
		Password:  "fake-password",
		APIs:      DefaultAPIs(),
		t:         t,
		sessions:  map[string]string{},
		calls:     map[string]int{},
		lastKeys:  map[string][]string{},
		failOnce:  map[string][]int{},
		failAfter: map[string]int{},
		ignore:    map[string]bool{},
		loseReply: map[string]bool{},
		passwords: map[string]string{},
		perms:     map[string]map[string]map[string]string{},
		custom:    map[string]bool{},
		fs:        map[string]*fsNode{},
		state:     map[string]any{},

		Users: []map[string]any{
			{"name": "admin", "uid": 1024, "description": "System default user", "email": "", "expired": "now"},
			{"name": "guest", "uid": 1025, "description": "Guest", "email": "", "expired": "now"},
		},
		Groups: []map[string]any{
			{"name": "administrators", "gid": 101, "description": "System default admin group"},
			{"name": "http", "gid": 1023, "description": "System default group for Web services"},
			{"name": "users", "gid": 100, "description": "System default group"},
		},
	}

	f.Server = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.Server.Close)

	return f
}

// URL is the fake's HTTPS origin.
func (f *Fake) URL() string {
	return f.Server.URL
}

// SetLoginCode makes every sign-in fail with this DSM code; 0 ends that.
func (f *Fake) SetLoginCode(code int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.loginCode = code
}

// SetRedirect answers every request with a 307 to target; "" ends that.
func (f *Fake) SetRedirect(target string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.redirect = target
}

// SetAPI changes what the API list reports for name, or adds it. An API needs
// a handler too to be answered: see AddAPI.
func (f *Fake) SetAPI(name string, api API) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.APIs[name] = api
}

// Logins counts successful and failed login requests.
func (f *Fake) Logins() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.logins
}

// Logouts counts logout requests.
func (f *Fake) Logouts() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.logouts
}

// Calls counts requests to api.method, such as "SYNO.Core.Share.list".
func (f *Fake) Calls(apiMethod string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.calls[apiMethod]
}

// LastKeys returns the parameter names of the latest request to api.method,
// without the envelope keys. Values are not kept.
func (f *Fake) LastKeys(apiMethod string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.lastKeys[apiMethod]...)
}

// FailAfterOnce makes the next request to api.method do its work and then
// report DSM code anyway.
func (f *Fake) FailAfterOnce(apiMethod string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.failAfter[apiMethod] = code
}

// LoseReplyOnce makes the next request to api.method, an upload too, do its
// work and then close the connection without an answer, as when the network
// fails between DSM acting and its reply arriving.
func (f *Fake) LoseReplyOnce(apiMethod string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.loseReply[apiMethod] = true
}

// injected is what a test queued for one request.
type injected struct {
	// code fails the request before it does anything, and after once it is done.
	code, after int
	// ignore answers success without doing anything.
	ignore bool
	// loseReply closes the connection once the request is done.
	loseReply bool
}

// takeInjected takes what is queued for the next request to key, in the session
// sid: a request that fails outright leaves the rest for the one after, and one
// that fails with a session code ends its session.
func (f *Fake) takeInjected(key, sid string) injected {
	f.mu.Lock()
	defer f.mu.Unlock()

	if code := f.popFailure(key); code != 0 {
		if code == 106 || code == 107 || code == 119 {
			delete(f.sessions, sid)
		}

		return injected{code: code}
	}

	in := injected{after: f.failAfter[key], ignore: f.ignore[key], loseReply: f.loseReply[key]}
	delete(f.failAfter, key)
	delete(f.ignore, key)
	delete(f.loseReply, key)

	return in
}

// popFailure returns the next queued failure for key, or 0. Callers hold f.mu.
func (f *Fake) popFailure(key string) int {
	queue := f.failOnce[key]
	if len(queue) == 0 {
		return 0
	}

	f.failOnce[key] = queue[1:]

	return queue[0]
}

// IgnoreOnce makes the next request to api.method answer success without
// doing anything, as DSM does when it acknowledges a write it never applies.
func (f *Fake) IgnoreOnce(apiMethod string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.ignore[apiMethod] = true
}

// FailOnce makes the next request to api.method fail with DSM code; called
// again, it queues another failure for the request after. A session code (106,
// 107, 119) also ends the caller's session.
func (f *Fake) FailOnce(apiMethod string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.failOnce[apiMethod] = append(f.failOnce[apiMethod], code)
}

// neverSent fails the test on a request DSM may well take but the provider
// chooses not to send, such as one that restarts a service. A request DSM
// itself refuses or was never recorded taking fails through f.t.Errorf.
func (f *Fake) neverSent(format string, args ...any) {
	f.t.Helper()
	f.t.Errorf("dsmfake: "+format, args...)
}

func (f *Fake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	redirect := f.redirect
	f.mu.Unlock()

	if redirect != "" {
		http.Redirect(w, r, redirect, http.StatusTemporaryRedirect)
		return
	}

	if r.Method != http.MethodPost {
		f.t.Errorf("dsmfake: %s request; the provider must only POST", r.Method)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	if r.URL.RawQuery != "" {
		f.t.Errorf("dsmfake: request URL carries a query string with keys %v", sortedKeys(r.URL.Query()))
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mediaType == "multipart/form-data" {
		f.upload(w, r)
		return
	}

	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/x-www-form-urlencoded" {
		f.t.Errorf("dsmfake: content type %q; want a form body", r.Header.Get("Content-Type"))
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		f.t.Errorf("dsmfake: unreadable form: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	form := r.PostForm
	api, method := form.Get("api"), form.Get("method")
	version, _ := strconv.Atoi(form.Get("version"))
	key := api + "." + method

	f.mu.Lock()
	f.calls[key]++
	f.lastKeys[key] = paramKeys(form)
	info, ok := f.APIs[api]
	f.mu.Unlock()

	if !ok || "/webapi/"+info.Path != r.URL.Path {
		replyFail(w, 102)
		return
	}

	if version < info.MinVersion || version > info.MaxVersion {
		replyFail(w, 104)
		return
	}

	switch api {
	case "SYNO.API.Info":
		f.apiInfo(w, form.Get("query"))
		return
	case "SYNO.API.Auth":
		f.auth(w, r, method)
		return
	}

	if !f.authorised(r) {
		replyFail(w, 119)
		return
	}

	if info.RequestFormat == "JSON" {
		for name, values := range form {
			if name == "api" || name == "version" || name == "method" || name == "_sid" {
				continue
			}

			for _, v := range values {
				if !json.Valid([]byte(v)) {
					f.t.Errorf("dsmfake: %s parameter %q is not JSON text on a JSON-format API", key, name)
				}
			}
		}
	}

	in := f.takeInjected(key, form.Get("_sid"))

	switch {
	case in.code != 0:
		replyFail(w, in.code)
	case in.ignore:
		replyOK(w, nil)
	case in.loseReply:
		f.serve(httptest.NewRecorder(), key, method, form)
		// net/http closes the connection, without a reply or a log line.
		panic(http.ErrAbortHandler)
	case in.after != 0:
		// Do the work, then report a failure, as DSM does when a reply is
		// lost or a handler errors after acting.
		f.serve(httptest.NewRecorder(), key, method, form)
		replyFail(w, in.after)
	default:
		f.answerRecorded(w, api, method, form.Get("version"), func(w http.ResponseWriter) { f.serve(w, key, method, form) })
	}
}

func (f *Fake) serve(w http.ResponseWriter, key, method string, form url.Values) {
	switch key {
	case "SYNO.Core.Share.list":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.shareList(w, form)
	case "SYNO.Core.Share.Permission.list", "SYNO.Core.Share.Permission.set":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.permission(w, method, form)
	case "SYNO.Core.Share.create", "SYNO.Core.Share.set", "SYNO.Core.Share.delete":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.share(w, method, form)
	case "SYNO.Core.User.list", "SYNO.Core.User.get", "SYNO.Core.User.create", "SYNO.Core.User.set", "SYNO.Core.User.delete":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.user(w, method, form)
	case "SYNO.Core.Group.list", "SYNO.Core.Group.get", "SYNO.Core.Group.create", "SYNO.Core.Group.set", "SYNO.Core.Group.delete":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.group(w, method, form.Get("name"), form.Get("description"))
	case "SYNO.FileStation.List.getinfo", "SYNO.FileStation.List.list", "SYNO.FileStation.CreateFolder.create",
		"SYNO.FileStation.Download.download", "SYNO.FileStation.Delete.delete":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.fileStation(w, key, form)
	default:
		for _, fam := range families {
			if fam.serve(f, w, key, method, form) {
				return
			}
		}

		if f.serveAdded(w, key, method, form) {
			return
		}

		replyFail(w, 103)
	}
}

func pick(m map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}

	return out
}

func (f *Fake) apiInfo(w http.ResponseWriter, query string) {
	if query != "all" {
		f.t.Errorf("dsmfake: SYNO.API.Info query = %q; the client asks for all", query)
	}

	f.mu.Lock()
	apis := maps.Clone(f.APIs)
	f.mu.Unlock()

	replyOK(w, apis)
}

func (f *Fake) auth(w http.ResponseWriter, r *http.Request, method string) {
	form := r.PostForm

	if form.Get("version") != "7" {
		f.t.Errorf("dsmfake: SYNO.API.Auth %s with version %q; the provider signs in with v7", method, form.Get("version"))
	}

	switch method {
	case "login":
		f.mu.Lock()
		f.logins++
		loginCode, password := f.loginCode, f.signInPassword()
		f.mu.Unlock()

		if form.Get("format") != "sid" || form.Get("enable_syno_token") != "yes" || form.Get("session") == "" {
			f.t.Errorf("dsmfake: login without format=sid, enable_syno_token=yes and a session name")
		}

		if loginCode != 0 {
			replyFail(w, loginCode)
			return
		}

		if form.Get("account") != f.Username || form.Get("passwd") != password {
			replyFail(w, 400)
			return
		}

		f.mu.Lock()
		f.nextID++
		sid := fmt.Sprintf("sid-%d", f.nextID)
		token := fmt.Sprintf("token-%d", f.nextID)
		f.sessions[sid] = token
		f.mu.Unlock()

		replyOK(w, map[string]any{"sid": sid, "synotoken": token, "account": f.Username, "device_id": "fake-device", "ik_message": "", "is_portal_port": false})
	case "logout":
		f.mu.Lock()
		f.logouts++
		delete(f.sessions, form.Get("_sid"))
		f.mu.Unlock()

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// signInPassword is the password DSM takes for the account Username: the one the
// user table holds once the account is in Users and was given one there, and
// Password until then. Callers hold f.mu.
func (f *Fake) signInPassword() string {
	if password, ok := f.passwords[f.Username]; ok && f.userIndex(f.Username) >= 0 {
		return password
	}

	return f.Password
}

func (f *Fake) authorised(r *http.Request) bool {
	sid := r.PostForm.Get("_sid")
	if sid == "" {
		f.t.Errorf("dsmfake: %s.%s without _sid in the form body", r.PostForm.Get("api"), r.PostForm.Get("method"))
		return false
	}

	f.mu.Lock()
	token, ok := f.sessions[sid]
	f.mu.Unlock()

	if !ok {
		return false
	}

	if r.Header.Get("X-SYNO-TOKEN") != token {
		f.t.Errorf("dsmfake: %s.%s without the session's X-SYNO-TOKEN header", r.PostForm.Get("api"), r.PostForm.Get("method"))
		return false
	}

	return true
}

// replyOK answers success. DSM leaves data out of a reply that has none.
func replyOK(w http.ResponseWriter, data any) {
	reply := map[string]any{"success": true}
	if data != nil {
		reply["data"] = data
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func replyFail(w http.ResponseWriter, code int) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"code": code}})
}

// paramKeys returns a request's parameter names without the envelope keys.
func paramKeys(form url.Values) []string {
	keys := make([]string, 0, len(form))
	for k := range form {
		switch k {
		case "api", "version", "method", "_sid":
			continue
		}

		keys = append(keys, k)
	}
	sort.Strings(keys)

	return keys
}

func orEmpty(items []map[string]any) []map[string]any {
	if items == nil {
		return []map[string]any{}
	}

	return items
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	return keys
}

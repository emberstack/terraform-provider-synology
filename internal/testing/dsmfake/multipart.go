package dsmfake

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Upload is a multipart request as the fake read it.
type Upload struct {
	// Fields are the text fields, envelope fields included.
	Fields url.Values
	// Files are the file parts, in the order they arrived.
	Files []UploadedFile
	// Order lists every part's form name after the envelope, in order.
	Order []string
	// CookieSession reports that the session travelled in the id cookie.
	CookieSession bool

	sid string
}

// UploadedFile is one file part of an upload.
type UploadedFile struct {
	Field   string
	Name    string
	Content []byte
}

func (up *Upload) fileFields() []string {
	names := make([]string, 0, len(up.Files))
	for _, file := range up.Files {
		names = append(names, file.Field)
	}

	return names
}

// upload reads a multipart POST, checks what every upload must carry, and
// hands it to the family of its API.
func (f *Fake) upload(w http.ResponseWriter, r *http.Request) {
	reader, err := r.MultipartReader()
	if err != nil {
		f.t.Errorf("dsmfake: unreadable multipart body: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	up := &Upload{Fields: url.Values{}}

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			f.t.Errorf("dsmfake: unreadable multipart part: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		data, err := io.ReadAll(part)
		if err != nil {
			f.t.Errorf("dsmfake: unreadable multipart part: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		name := part.FormName()

		switch name {
		case "api", "version", "method", "_sid":
		default:
			up.Order = append(up.Order, name)
		}

		if part.FileName() != "" {
			up.Files = append(up.Files, UploadedFile{Field: name, Name: part.FileName(), Content: data})
			continue
		}

		up.Fields.Set(name, string(data))
	}

	api, method := up.Fields.Get("api"), up.Fields.Get("method")
	key := api + "." + method
	version, _ := strconv.Atoi(up.Fields.Get("version"))

	f.mu.Lock()
	f.calls[key]++
	keys := paramKeys(up.Fields)
	for _, file := range up.Files {
		if file.Field != "file" {
			keys = append(keys, file.Field)
		}
	}
	slices.Sort(keys)
	f.lastKeys[key] = keys
	info, ok := f.APIs[api]
	f.mu.Unlock()

	if !ok || "/webapi/"+info.Path != r.URL.Path {
		f.t.Errorf("dsmfake: multipart body for %s, which the fake does not take uploads for", key)
		replyFail(w, 102)
		return
	}

	if version < info.MinVersion || version > info.MaxVersion {
		replyFail(w, 104)
		return
	}

	if len(up.Files) == 0 {
		f.t.Errorf("dsmfake: %s upload without a file part", key)
		replyFail(w, 400)
		return
	}

	// DSM's File Station reads the session from the id cookie only; other
	// upload handlers read it from the body.
	sid := up.Fields.Get("_sid")
	if cookie, err := r.Cookie("id"); err == nil {
		sid, up.CookieSession = cookie.Value, true
	}

	up.sid = sid

	f.mu.Lock()
	token, live := f.sessions[sid]
	f.mu.Unlock()

	if !live {
		replyFail(w, 119)
		return
	}

	if r.Header.Get("X-SYNO-TOKEN") != token {
		f.t.Errorf("dsmfake: %s upload without the session's X-SYNO-TOKEN header", key)
		replyFail(w, 119)
		return
	}

	for _, fam := range families {
		if fam.upload != nil && fam.upload(f, w, key, up) {
			return
		}
	}

	if h := f.added(api); h != nil {
		f.answer(w, key, h, Request{Method: method, Form: up.Fields, Files: up.Files, Order: up.Order, sid: sid})
		return
	}

	f.t.Errorf("dsmfake: multipart body for %s, which the fake does not take uploads for", key)
	replyFail(w, 103)
}

// Request is one call to an API a test added with AddAPI.
type Request struct {
	Method string
	// Form holds the parameters, or an upload's text fields, as sent.
	Form url.Values
	// Files and Order are an upload's file parts and the order of all its
	// parts; empty for a form request.
	Files []UploadedFile
	Order []string

	sid string
}

// Handler answers a call to an API a test added: the data of a success reply,
// or a DSM error code.
type Handler func(f *Fake, r Request) (data any, code int)

// AddAPI adds an API that only this test uses, such as one exercising a
// client feature no family needs yet: DSM's API list advertises it as api,
// and h answers its form and multipart calls. FailOnce, FailAfterOnce,
// IgnoreOnce and LoseReplyOnce apply to it as to any method.
func (f *Fake) AddAPI(name string, api API, h Handler) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.APIs[name] = api

	if f.extra == nil {
		f.extra = map[string]Handler{}
	}

	f.extra[name] = h
}

func (f *Fake) added(api string) Handler {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.extra[api]
}

// answer runs h for an upload to a test-added API, applying queued
// failures.
func (f *Fake) answer(w http.ResponseWriter, key string, h Handler, r Request) {
	applyInjected(w, f.takeInjected(key, r.sid), nil, func(w http.ResponseWriter) {
		data, failed := h(f, r)
		if failed != 0 {
			replyFail(w, failed)
			return
		}

		replyOK(w, data)
	})
}

// applyInjected answers an upload with work, changed by what a test queued for
// it, as handle does for a form request. ignored is the data of the success
// reply to an upload that is acknowledged but not applied. Callers do not
// hold f.mu.
func applyInjected(w http.ResponseWriter, in injected, ignored any, work func(w http.ResponseWriter)) {
	switch {
	case in.code != 0:
		replyFail(w, in.code)
	case in.ignore:
		replyOK(w, ignored)
	case in.loseReply:
		work(httptest.NewRecorder())
		// net/http closes the connection, without a reply or a log line.
		panic(http.ErrAbortHandler)
	case in.after != 0:
		work(httptest.NewRecorder())
		replyFail(w, in.after)
	default:
		work(w)
	}
}

// serveAdded answers a form call to a test-added API; it reports false for
// any other API.
func (f *Fake) serveAdded(w http.ResponseWriter, key, method string, form url.Values) bool {
	api := strings.TrimSuffix(key, "."+method)

	h := f.added(api)
	if h == nil {
		return false
	}

	// handle has applied the queued failures already.
	data, code := h(f, Request{Method: method, Form: form, sid: form.Get("_sid")})
	if code != 0 {
		replyFail(w, code)
	} else {
		replyOK(w, data)
	}

	return true
}

package dsmfake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Version names the DSM release the pinned recordings come from, and their
// directory. tools/pinfixtures writes there.
const Version = "7.4.1-90080u2"

// FixtureDir is the directory holding the pinned recordings, found from any
// package's directory, where go test runs its tests.
func FixtureDir() string {
	fixtures := filepath.Join("internal", "dsm", "testdata", Version)

	for up := "."; ; up = filepath.Join(up, "..") {
		if _, err := os.Stat(filepath.Join(up, "go.mod")); err == nil {
			return filepath.Join(up, fixtures)
		}

		if dir, err := filepath.Abs(up); err != nil || dir == filepath.Dir(dir) {
			return fixtures
		}
	}
}

// answerRecorded runs work, which answers version of api.method, and fails the
// test when it answers with an error DSM was never recorded giving there: such
// an answer is a guess, and what the provider does with it is tested against
// the guess. Errors a test injects are not checked, and an API a test added
// with AddAPI answers as the test says.
func (f *Fake) answerRecorded(w http.ResponseWriter, api, method, version string, work func(w http.ResponseWriter)) {
	if f.added(api) != nil {
		work(w)
		return
	}

	seen := &replyCopy{ResponseWriter: w}
	work(seen)

	var reply struct {
		Success *bool `json:"success"`
		Error   struct {
			Code int `json:"code"`
		} `json:"error"`
	}

	if seen.fault || json.Unmarshal(seen.body.Bytes(), &reply) != nil || reply.Success == nil || *reply.Success {
		return
	}

	key, code := api+"."+method, reply.Error.Code
	if slices.Contains(unrecorded[key], code) || pinnedError(key, version, code) {
		return
	}

	f.t.Errorf("dsmfake: %s v%s answered error %d, which DSM %s was never recorded answering; record it, or do not answer it",
		key, version, code, Version)
}

func pinnedError(key, version string, code int) bool {
	return pinnedNames()[fmt.Sprintf("%s.v%s.err-%d.json", key, version, code)]
}

// pinnedNames holds the file name of every pinned recording.
var pinnedNames = sync.OnceValue(func() map[string]bool {
	names := map[string]bool{}

	entries, _ := os.ReadDir(FixtureDir()) // Without it every error counts as unrecorded.
	for _, e := range entries {
		names[e.Name()] = true
	}

	return names
})

// replyFault answers with an error a test asked for, through a helper of the
// fake such as BusyTaskReadsAfterWrite; it need not be a recorded one.
func replyFault(w http.ResponseWriter, code int) {
	if r, ok := w.(*replyCopy); ok {
		r.fault = true
	}

	replyFail(w, code)
}

// replyCopy keeps a copy of a JSON reply.
type replyCopy struct {
	http.ResponseWriter
	body  bytes.Buffer
	fault bool
}

func (r *replyCopy) Write(p []byte) (int, error) {
	if strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") {
		r.body.Write(p)
	}

	return r.ResponseWriter.Write(p)
}

// unrecorded lists the errors the fake answers although no recording has them,
// by method. It may only shrink: a new answer needs a recording, and an entry
// goes once its error is pinned.
var unrecorded = map[string][]int{
	// The answer to a wrong password, seen on DSM 7.4.1. A contract step would
	// send a wrong one on every run, and Auto Block counts those.
	"SYNO.Core.User.PasswordConfirm.auth": {3121},
}

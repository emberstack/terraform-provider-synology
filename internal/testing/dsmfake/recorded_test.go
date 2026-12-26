package dsmfake

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The list of unrecorded errors only shrinks: an entry goes once DSM was
// recorded giving that error.
func TestUnrecordedErrorsHaveNoPin(t *testing.T) {
	t.Parallel()

	for key, codes := range unrecorded {
		for _, code := range codes {
			if pins, err := filepath.Glob(filepath.Join(FixtureDir(), fmt.Sprintf("%s.v*.err-%d.json", key, code))); err != nil || len(pins) > 0 {
				t.Errorf("%s error %d is pinned (%v, %v); take it off the list", key, code, pins, err)
			}
		}
	}

	if _, err := os.Stat(FixtureDir()); err != nil {
		t.Error(err)
	}
}

// failures collects what the fake reports instead of failing the test.
type failures struct {
	testing.TB
	got []string
}

func (f *failures) Errorf(format string, args ...any) {
	f.got = append(f.got, fmt.Sprintf(format, args...))
}

func TestAnswerRecorded(t *testing.T) {
	t.Parallel()

	const api = "SYNO.Core.Group"

	for name, tc := range map[string]struct {
		api    string
		answer func(w http.ResponseWriter)
		want   bool
	}{
		"success":             {api, func(w http.ResponseWriter) { replyOK(w, nil) }, false},
		"an unrecorded error": {api, func(w http.ResponseWriter) { replyFail(w, 4999) }, true},
		"with details":        {api, func(w http.ResponseWriter) { replyFailPaths(w, 4999, 408, "/share") }, true},
		"a fault asked for":   {api, func(w http.ResponseWriter) { replyFault(w, 4999) }, false},
		"a recorded error":    {"SYNO.Core.ACL", func(w http.ResponseWriter) { replyFail(w, 6200) }, false},
		"a test's own API":    {"SYNO.Test", func(w http.ResponseWriter) { replyFail(w, 4999) }, false},
	} {
		fails := &failures{TB: t}
		f := &Fake{t: fails, extra: map[string]Handler{"SYNO.Test": func(*Fake, Request) (any, int) { return nil, 0 }}}

		w := httptest.NewRecorder()
		f.answerRecorded(w, tc.api, "get", "1", tc.answer)

		if got := strings.Join(fails.got, "\n"); (got != "") != tc.want || (tc.want && !strings.Contains(got, "4999")) {
			t.Errorf("%s: reported %q, want a report %v", name, got, tc.want)
		}

		if !strings.Contains(w.Body.String(), "success") {
			t.Errorf("%s: the answer did not go out: %q", name, w.Body.String())
		}
	}
}

package filestation_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// taskStatus is the status method of a task API only these tests have, so
// that a task can report what no fake task does.
var taskStatus = client.Method{API: "SYNO.Test.Task", Name: "status", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

// taskClient is a client of a fake whose taskStatus answers status, or the
// DSM error code.
func taskClient(t *testing.T, status any, code int) *client.Client {
	t.Helper()

	f, c := fakeClient(t)
	f.AddAPI(taskStatus.API, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) { return status, code })

	return c
}

func TestWaitTaskReportsAFailedTask(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		status map[string]any
		codes  []int
	}{
		{"status FAIL", map[string]any{"finished": true, "status": "FAIL"}, nil},
		{"result fail", map[string]any{"finished": true, "result": "fail"}, nil},
		{"progress -1", map[string]any{"finished": true, "progress": -1}, nil},
		{"errors", map[string]any{"finished": true, "errors": []map[string]any{{"code": 1003, "path": "/s/a"}}}, []int{1003}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := filestation.WaitTask(context.Background(), taskClient(t, tc.status, 0), taskStatus, "t1", time.Second)

			var failed *filestation.TaskFailedError
			if !errors.As(err, &failed) || !slices.Equal(failed.Codes, tc.codes) {
				t.Errorf("got %v, want a TaskFailedError with codes %v", err, tc.codes)
			}
		})
	}
}

func TestWaitTaskRefusesAStatusItCannotRead(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		status any
	}{
		{"not an object", []int{1}},
		{"no finished flag", map[string]any{"progress": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := filestation.WaitTask(context.Background(), taskClient(t, tc.status, 0), taskStatus, "t1", time.Second)

			var unexpected *client.UnexpectedReplyError
			if !errors.As(err, &unexpected) {
				t.Errorf("got %v, want an UnexpectedReplyError", err)
			}
		})
	}
}

func TestWaitTaskReportsATaskDSMDropped(t *testing.T) {
	t.Parallel()

	_, err := filestation.WaitTask(context.Background(), taskClient(t, nil, filestation.CodeNoSuchTask), taskStatus, "t1", time.Second)
	if !filestation.IsTaskGone(err) {
		t.Errorf("got %v, want a TaskGoneError", err)
	}
}

// A task that outlasts the wait and one whose wait was cancelled are told
// apart: only the first is a timeout.
func TestWaitTaskThatEndsBeforeTheTask(t *testing.T) {
	t.Parallel()

	c := taskClient(t, map[string]any{"finished": false}, 0)

	_, err := filestation.WaitTask(context.Background(), c, taskStatus, "t1", time.Millisecond)

	var timeout *filestation.TaskTimeoutError
	if !errors.As(err, &timeout) {
		t.Errorf("after its budget: got %v, want a TaskTimeoutError", err)
	}

	// The client is signed in by now, so the cancel falls into the pause
	// between two status calls.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	time.AfterFunc(200*time.Millisecond, cancel)

	_, err = filestation.WaitTask(ctx, c, taskStatus, "t1", time.Minute)

	var stopped *filestation.WaitStoppedError
	if !errors.As(err, &stopped) || !errors.Is(err, context.Canceled) || errors.As(err, &timeout) {
		t.Errorf("cancelled: got %v, want a WaitStoppedError for the cancel", err)
	}
}

// A read task DSM drops before reporting it is started once more, and only
// once.
func TestReadTaskIsStartedOnceMore(t *testing.T) {
	t.Parallel()

	f, c := fakeClient(t)
	f.AddFile("/s/a.txt", []byte("a"))

	f.FailOnce("SYNO.FileStation.MD5.status", filestation.CodeNoSuchTask)

	if sum, err := filestation.MD5(context.Background(), c, "/s/a.txt", 5*time.Second); err != nil || sum != "0cc175b9c0f1b6a831c399e269772661" {
		t.Errorf("dropped once: got %q, %v", sum, err)
	}

	f.FailOnce("SYNO.FileStation.MD5.status", filestation.CodeNoSuchTask)
	f.FailOnce("SYNO.FileStation.MD5.status", filestation.CodeNoSuchTask)

	if _, err := filestation.MD5(context.Background(), c, "/s/a.txt", 5*time.Second); !filestation.IsTaskGone(err) {
		t.Errorf("dropped twice: got %v, want a TaskGoneError", err)
	}

	if n := f.Calls("SYNO.FileStation.MD5.start"); n != 4 {
		t.Errorf("%d tasks were started, want 4", n)
	}
}

// Entries reads a folder that takes more than one list page and more than one
// getinfo request: 1000 paths a page, 100 a request.
func TestEntriesReadsEveryPage(t *testing.T) {
	t.Parallel()

	const n = 1001

	f, c := fakeClient(t)
	for i := range n {
		f.AddFile(fmt.Sprintf("/s/many/%04d", i), nil)
	}

	entries, err := filestation.Entries(context.Background(), c, "/s/many")
	if err != nil {
		t.Fatal(err)
	}

	paths := map[string]bool{}
	for _, e := range entries {
		paths[e.Path] = true
	}

	if len(entries) != n || len(paths) != n {
		t.Errorf("got %d entries with %d paths, want %d", len(entries), len(paths), n)
	}

	if lists, infos := f.Calls("SYNO.FileStation.List.list"), f.Calls("SYNO.FileStation.List.getinfo"); lists != 2 || infos != 11 {
		t.Errorf("%d list and %d getinfo requests, want 2 and 11", lists, infos)
	}
}

// A getinfo reply that does not answer for the path that was asked is an
// error, never a missing path: a missing path leaves state.
func TestStatRefusesAReplyItCannotRead(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, files, want string }{
		{"no entry", `[]`, "one entry per path"},
		{"no isdir", `[{"path": "/s/a"}]`, "lacks its path or isdir"},
		{"no path", `[{"isdir": true}]`, "lacks its path or isdir"},
		{"another path", `[{"path": "/s/b", "isdir": true}]`, "a different path"},
		{"another code", `[{"path": "/s/a", "code": 407}]`, "407"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			fake := f.Server.Config.Handler

			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.PostFormValue("method") != "getinfo" {
					fake.ServeHTTP(w, r)
					return
				}

				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"success": true, "data": {"files": `+tc.files+`}}`)
			}))
			t.Cleanup(srv.Close)

			c, err := client.New(client.Config{Endpoint: srv.URL, Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true})
			if err != nil {
				t.Fatal(err)
			}

			_, found, err := filestation.Stat(context.Background(), c, "/s/a")
			if found || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got found %v, %v; want an error with %q", found, err, tc.want)
			}
		})
	}
}

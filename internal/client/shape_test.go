package client_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Clients that record into one directory at the same time lose nothing of each
// other's shapes.
func TestRecordingsOfSeveralClientsMerge(t *testing.T) {
	t.Parallel()

	const api = "SYNO.Test.Keys"

	var calls atomic.Int32

	f := dsmfake.New(t)
	f.AddAPI(api, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) {
			return map[string]any{"key-" + strconv.Itoa(int(calls.Add(1))): 1}, 0
		})

	dir := t.TempDir()
	m := client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

	const clients = 12

	var wg sync.WaitGroup
	for range clients {
		c := newClient(t, client.Config{Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true, ShapeDir: dir})

		wg.Go(func() {
			if err := c.Call(context.Background(), m, nil, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	raw, err := os.ReadFile(filepath.Join(dir, api+".get.v1.ok.json")) //nolint:gosec // A recording this test wrote to its own temporary folder.
	if err != nil {
		t.Fatal(err)
	}

	var recorded struct {
		Response struct {
			Data map[string]string `json:"data"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &recorded); err != nil || len(recorded.Response.Data) != clients {
		t.Errorf("the recording holds %d of %d keys: %v", len(recorded.Response.Data), clients, err)
	}

	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// A directory that cannot be written is reported once and fails no call.
func TestRecordingFailureIsLoggedOnce(t *testing.T) {
	t.Parallel()

	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var failures atomic.Int32

	f := thingFake(t)
	c := newClient(t, client.Config{
		Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true,
		ShapeDir: filepath.Join(blocker, "shapes"),
		Log: func(_ context.Context, msg string, _ map[string]any) {
			if strings.Contains(msg, "cannot record") {
				failures.Add(1)
			}
		},
	})

	for range 2 {
		if _, err := listThings(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}

	if n := failures.Load(); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
}

// Package dsmtest checks the fake DSM against recordings of the real one.
//
// Each family package under internal/dsm has a contract: a scenario that
// calls DSM the way the provider does, including the refusals it relies on,
// and asserts DSM's answers. The scenario runs twice. Live (TestAcc*Contract)
// it runs against a real or virtual DSM and, with SYNOLOGY_RECORD_SHAPES set,
// records the shape of every reply; those recordings are pinned in
// internal/dsm/testdata. Offline (Test*Contract) it runs against dsmfake, and
// CheckShapes compares what the fake answered with the pinned recordings, so
// the fake cannot drift from DSM without a test failing.
package dsmtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Version names the DSM release the pinned recordings come from, and their
// directory. tools/pinfixtures writes there.
const Version = dsmfake.Version

// Prefix starts the name of every object a contract creates, as the write
// guard requires.
const Prefix = "tfacc-"

// FixtureDir is the directory holding the pinned recordings.
func FixtureDir() string { return dsmfake.FixtureDir() }

// FakeClient returns a client for f with the write guard on, recording reply
// shapes into a new directory, which it returns.
func FakeClient(t *testing.T, f *dsmfake.Fake) (*client.Client, string) {
	t.Helper()

	dir := t.TempDir()

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		ShapeDir:           dir,
		WritePrefix:        Prefix,
		WriteSettings:      true,
	})
	if err != nil {
		t.Fatal(err)
	}

	return c, dir
}

// Str returns *p, or "<nil>": contract assertions read fields DSM may leave
// out without dereferencing nil.
func Str(p *string) string {
	if p == nil {
		return "<nil>"
	}

	return *p
}

// True reports whether p is set and true.
func True(p *bool) bool {
	return p != nil && *p
}

// recording is one shape file, as the client writes it.
type recording struct {
	API         string         `json:"api"`
	Method      string         `json:"method"`
	HTTPStatus  int            `json:"http_status"`
	ErrorCode   *int           `json:"error_code"`
	RequestKeys []string       `json:"request_keys"`
	Response    any            `json:"response"`
	Headers     map[string]any `json:"response_headers"`
}

// CheckShapes compares every recording in dir with the pinned recording of
// the same name, and fails the test:
//   - for a recording with no pinned counterpart: DSM was never recorded
//     answering that method that way;
//   - for a request key the client sent that DSM's recording lacks;
//   - for a key or type in the fake's reply that DSM's recording lacks;
//   - for a pinned recording of one of apis (API name prefixes) the run did
//     not produce, so the contract keeps every recorded answer exercised.
//
// SYNO.API.Info is never pinned: its reply lists every installed package.
func CheckShapes(t *testing.T, dir string, apis ...string) {
	t.Helper()

	produced := map[string]bool{}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading recordings: %v", err)
	}

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "SYNO.API.Info.") {
			continue
		}

		produced[name] = true

		got, err := load(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}

		want, err := load(filepath.Join(FixtureDir(), name))
		if err != nil {
			t.Errorf("%s: the fake answered in a way DSM %s was never recorded answering (%v)", name, Version, err)
			continue
		}

		for _, problem := range differences(got, want) {
			t.Errorf("%s: %s", name, problem)
		}
	}

	pinned, err := os.ReadDir(FixtureDir())
	if err != nil {
		t.Fatalf("reading pinned recordings: %v", err)
	}

	for _, e := range pinned {
		for _, api := range apis {
			if strings.HasPrefix(e.Name(), api) && !produced[e.Name()] {
				t.Errorf("%s is pinned, but the contract never produced it", e.Name())
			}
		}
	}
}

// CheckServiceShapes is CheckShapes for a test that drives whole resources
// rather than a contract's scenario: it does not ask for every pinned recording,
// and leaves out errors without one: the test may have injected them, and the
// fake itself fails a test it answers with an unrecorded error of its own. A
// success reply, or a file, must have one: exempt names methods without, such
// as "SYNO.Core.Group.create".
func CheckServiceShapes(t testing.TB, dir string, exempt ...string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Errorf("reading recordings: %v", err)
		return
	}

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "SYNO.API.Info.") {
			continue
		}

		got, err := load(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}

		want, err := load(filepath.Join(FixtureDir(), name))
		if errors.Is(err, fs.ErrNotExist) {
			failed := !strings.HasSuffix(name, ".ok.json") && !strings.HasSuffix(name, ".file.json")
			if !failed && !slices.Contains(exempt, got.API+"."+got.Method) {
				t.Errorf("%s: the fake answered in a way DSM %s was never recorded answering", name, Version)
			}

			continue
		}

		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}

		for _, problem := range differences(got, want) {
			t.Errorf("%s: %s", name, problem)
		}
	}
}

// differences lists where got, a recording of the fake, is not covered by want,
// DSM's.
func differences(got, want recording) []string {
	var problems []string

	if got.HTTPStatus != want.HTTPStatus {
		problems = append(problems, fmt.Sprintf("HTTP status %d, DSM answered %d", got.HTTPStatus, want.HTTPStatus))
	}

	for _, k := range got.RequestKeys {
		if !slices.Contains(want.RequestKeys, k) {
			problems = append(problems, fmt.Sprintf("the client sent %q, which DSM was never recorded receiving", k))
		}
	}

	if fmt.Sprint(got.Headers) != fmt.Sprint(want.Headers) {
		problems = append(problems, fmt.Sprintf("response headers %v, DSM answered %v", got.Headers, want.Headers))
	}

	return append(problems, compare("response", got.Response, want.Response)...)
}

func load(file string) (recording, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // A recording in the test's own directories.
	if err != nil {
		return recording{}, err
	}

	var r recording
	if err := json.Unmarshal(raw, &r); err != nil {
		return recording{}, err
	}

	return r, nil
}

// compare lists where the fake's shape got is not covered by DSM's shape
// want: every key and type the fake returned must be one DSM returned.
func compare(at string, got, want any) []string {
	if want == "mixed" {
		return nil
	}

	switch g := got.(type) {
	case map[string]any:
		w, ok := want.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s is an object, DSM's is %v", at, want)}
		}

		var problems []string
		for k, v := range g {
			wv, ok := w[k]
			if !ok && k == client.NullableKey {
				problems = append(problems, fmt.Sprintf("%s is null in some replies, DSM's never is", at))
				continue
			}

			if !ok {
				problems = append(problems, fmt.Sprintf("%s.%s is not in DSM's reply", at, k))
				continue
			}

			problems = append(problems, compare(at+"."+k, v, wv)...)
		}

		return problems
	case []any:
		w, ok := want.([]any)
		if !ok {
			return []string{fmt.Sprintf("%s is an array, DSM's is %v", at, want)}
		}

		if len(g) == 0 || len(w) == 0 {
			return nil
		}

		return compare(at+"[]", g[0], w[0])
	case string:
		if w, ok := want.(map[string]any); ok && g == "null" && w[client.NullableKey] != nil {
			return nil
		}

		w, ok := want.(string)
		if !ok {
			return []string{fmt.Sprintf("%s is %s, DSM's is %v", at, g, want)}
		}

		for _, typ := range strings.Split(g, "|") {
			if !slices.Contains(strings.Split(w, "|"), typ) {
				return []string{fmt.Sprintf("%s is %s, DSM's is %s", at, g, w)}
			}
		}

		return nil
	default:
		return []string{fmt.Sprintf("%s has an unreadable shape", at)}
	}
}

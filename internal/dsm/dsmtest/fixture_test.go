package dsmtest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
)

// The pinned recordings are public: none may hold a value, or name an object,
// an address or an id.
func TestPinnedRecordingsNameNothing(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join(dsmtest.FixtureDir(), "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no pinned recordings in %s: %v", dsmtest.FixtureDir(), err)
	}

	for _, file := range files {
		raw, err := os.ReadFile(file) //nolint:gosec // A pinned recording.
		if err != nil {
			t.Fatal(err)
		}

		for _, problem := range dsmtest.RecordingProblems(raw) {
			t.Errorf("%s: %s", filepath.Base(file), problem)
		}
	}
}

func TestRecordingProblems(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ response, want string }{
		"clean":          {`{"data":{"items":[{"name":"null|string","2fa_status":"bool","com.docker.compose.project":"string"}]}}`, ""},
		"no keys":        {`{"data":{"*":{"id":"string"}}}`, ""},
		"a value":        {`{"data":{"name":"admin"}}`, "response.data.name holds a value"},
		"a number":       {`{"data":{"total":3}}`, "response.data.total holds a value"},
		"test object":    {`{"data":{"tfacc-1a2b":{"id":"string"}}}`, "names an object of the acceptance tests"},
		"address":        {`{"data":[{"192.0.2.1":"string"}]}`, "is an address"},
		"host":           {`{"data":{"nas.example.com":"string"}}`, "looks like a host"},
		"path":           {`{"data":{"/volume1":"string"}}`, "looks like a path"},
		"UUID":           {`{"data":{"6f1a2b3c-0000-4000-8000-123456789abc":"string"}}`, "holds an id"},
		"digest":         {`{"data":{"0123456789abcdef0123":"string"}}`, "holds an id"},
		"the run's user": {`{"data":{"Tf-Admin":"string"}}`, "is a name of the recording run"},
	} {
		got := strings.Join(dsmtest.RecordingProblems([]byte(`{"request_keys":["name"],"response":`+tc.response+`}`), "", "tf-admin"), "\n")
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want it to say %q", name, got, tc.want)
		}
	}
}

// failures collects what a check reports instead of failing the test.
type failures struct {
	testing.TB
	got []string
}

func (f *failures) Helper() {}

func (f *failures) Errorf(format string, args ...any) {
	f.got = append(f.got, fmt.Sprintf(format, args...))
}

func TestCheckServiceShapes(t *testing.T) {
	t.Parallel()

	const list = "SYNO.Core.Group.list.v1.ok.json"

	pinned, err := os.ReadFile(filepath.Join(dsmtest.FixtureDir(), list))
	if err != nil {
		t.Fatal(err)
	}

	const unknown = `{"api":"SYNO.Test","method":"get","http_status":200}`

	for name, tc := range map[string]struct {
		file, text string
		exempt     []string
		want       string
	}{
		"as DSM answers":       {file: list, text: string(pinned)},
		"a key DSM never sent": {file: list, text: strings.Replace(string(pinned), `"response": {`, `"response": {"tfacc": "string",`, 1), want: "tfacc"},
		"an unrecorded answer": {file: "SYNO.Test.get.v1.ok.json", text: unknown, want: "never recorded answering"},
		"an exempt one":        {file: "SYNO.Test.get.v1.ok.json", text: unknown, exempt: []string{"SYNO.Test.get"}},
		"an injected error":    {file: "SYNO.Test.get.v1.err-117.json", text: unknown},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.text), 0o600); err != nil {
			t.Fatal(err)
		}

		f := &failures{TB: t}
		dsmtest.CheckServiceShapes(f, dir, tc.exempt...)

		got := strings.Join(f.got, "\n")
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want it to say %q", name, got, tc.want)
		}
	}
}

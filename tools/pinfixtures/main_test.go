package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// write writes a recording of keys, each a string, to name in dir.
func write(t *testing.T, dir, name string, keys ...string) {
	t.Helper()

	text := `{"request_keys":["name"],"response":{"` + strings.Join(keys, `":"string","`) + `":"string"}}`
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // The test's own temporary folder.
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

func TestPin(t *testing.T) {
	t.Parallel()

	const a, b = "SYNO.Test.a.v1.ok.json", "SYNO.Test.b.v1.ok.json"

	t.Run("full run", func(t *testing.T) {
		t.Parallel()

		from, to := t.TempDir(), t.TempDir()
		write(t, to, a, "gone", "kept")
		write(t, from, a, "kept", "added")
		write(t, from, "SYNO.API.Info.query.v1.ok.json", "x")
		write(t, from, "SYNO.Test.a.v1.err-119.json", "x")

		var out bytes.Buffer
		if err := pin(&out, from, to, false, nil); err != nil {
			t.Fatal(err)
		}

		if text := read(t, to, a); strings.Contains(text, "gone") || !strings.Contains(text, "added") || !strings.HasSuffix(text, "}\n") || strings.Contains(text, "\r") {
			t.Errorf("pinned %q", text)
		}

		if !strings.Contains(out.String(), "new key in "+a+": response.added\n") || strings.Contains(out.String(), "response.kept") {
			t.Errorf("reported %q", out.String())
		}

		if entries, _ := os.ReadDir(to); len(entries) != 1 {
			t.Errorf("%d files pinned, want 1", len(entries))
		}
	})

	t.Run("narrowed run", func(t *testing.T) {
		t.Parallel()

		from, to := t.TempDir(), t.TempDir()
		write(t, to, a, "kept")
		write(t, to, b, "kept")
		write(t, from, a, "added")

		before := read(t, to, a)

		if err := pin(&bytes.Buffer{}, from, to, false, nil); err == nil || !strings.Contains(err.Error(), b) || !strings.Contains(err.Error(), "-partial") {
			t.Errorf("error = %v, want it to name what is missing and -partial", err)
		}

		if read(t, to, a) != before {
			t.Error("a refused run changed a fixture")
		}

		if err := pin(&bytes.Buffer{}, from, to, true, nil); err != nil {
			t.Fatal(err)
		}

		if text := read(t, to, a); !strings.Contains(text, "kept") || !strings.Contains(text, "added") {
			t.Errorf("merged %q", text)
		}
	})

	t.Run("a name of the run", func(t *testing.T) {
		t.Parallel()

		from, to := t.TempDir(), t.TempDir()
		write(t, from, a, "tf-admin")
		write(t, from, b, "fine")

		if err := pin(&bytes.Buffer{}, from, to, true, []string{"TF-Admin"}); err == nil || !strings.Contains(err.Error(), "tf-admin") {
			t.Errorf("error = %v, want the key refused", err)
		}

		if entries, _ := os.ReadDir(to); len(entries) != 0 {
			t.Errorf("%d files pinned by a refused run", len(entries))
		}
	})
}

func TestRunNames(t *testing.T) {
	t.Parallel()

	env := map[string]string{"SYNOLOGY_USERNAME": "tf-admin", "SYNOLOGY_ENDPOINT": "https://dsm.test:5001"}
	if got := runNames(func(name string) string { return env[name] }); !slices.Equal(got, []string{"tf-admin", "dsm.test"}) {
		t.Errorf("runNames = %v", got)
	}
}

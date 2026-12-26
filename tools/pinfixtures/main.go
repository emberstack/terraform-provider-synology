// Command pinfixtures copies reply-shape recordings from a live acceptance
// run (SYNOLOGY_RECORD_SHAPES) into internal/dsm/testdata, where the offline
// contract tests compare the fake DSM against them.
//
// It leaves out SYNO.API.Info, whose reply lists every package installed on
// the DSM it came from, and session errors (106, 107, 119), which a live run
// may or may not meet.
//
// A full run replaces the pinned recordings, so a key DSM stopped returning goes
// away. A run that did not produce every pinned recording is refused: it was
// narrowed, and its smaller shapes would hide what DSM returns. With -partial its
// recordings are merged into the pinned ones instead, and none is lost.
//
// The fixtures are public. Nothing is pinned when a recording holds a value or a
// key that names something of the test DSM (dsmtest.RecordingProblems, with the
// account and the host the environment names). Every reply key the pinned
// recording did not have is printed: read them, for a name no rule can tell from
// a field.
//
//	go run ./tools/pinfixtures -from <recordings> [-partial]
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
)

var skip = regexp.MustCompile(`^SYNO\.API\.Info\.|\.err-(106|107|119)\.json$`)

func main() {
	from := flag.String("from", "", "directory a live run recorded reply shapes into")
	to := flag.String("to", filepath.Join("internal", "dsm", "testdata", dsmtest.Version), "fixture directory")
	partial := flag.Bool("partial", false, "the run was narrowed: merge its recordings into the pinned ones")
	flag.Parse()

	if *from == "" {
		fmt.Fprintln(os.Stderr, "usage: pinfixtures -from <recordings> [-to <fixtures>] [-partial]")
		os.Exit(2)
	}

	if err := pin(os.Stdout, *from, *to, *partial, runNames(os.Getenv)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// runNames returns the names of the recording run no recording may hold: the
// account and DSM's host.
func runNames(getenv func(string) string) []string {
	names := []string{getenv("SYNOLOGY_USERNAME")}

	if u, err := url.Parse(getenv("SYNOLOGY_ENDPOINT")); err == nil {
		names = append(names, u.Hostname())
	}

	return names
}

func pin(out io.Writer, from, to string, partial bool, names []string) error {
	recorded, err := readRecordings(from)
	if err != nil {
		return err
	}

	if len(recorded) == 0 {
		return fmt.Errorf("no recordings in %s", from)
	}

	pinned, err := readRecordings(to)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	var problems []string

	for _, name := range slices.Sorted(maps.Keys(recorded)) {
		for _, problem := range dsmtest.RecordingProblems(recorded[name], names...) {
			problems = append(problems, name+": "+problem)
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("nothing pinned: the recordings hold more than DSM's reply shapes; remove the key, or give an object keyed by id an entry in its method's KeyedShapes:\n  %s",
			strings.Join(problems, "\n  "))
	}

	if !partial {
		var missing []string

		for _, name := range slices.Sorted(maps.Keys(pinned)) {
			if recorded[name] == nil {
				missing = append(missing, name)
			}
		}

		if len(missing) > 0 {
			return fmt.Errorf("nothing pinned: the run did not produce %d pinned recordings; run every contract, delete a recording DSM no longer gives, or merge a narrowed run with -partial:\n  %s",
				len(missing), strings.Join(missing, "\n  "))
		}
	}

	// Pinned fixtures are committed source files, readable like the rest of the
	// checkout.
	if err := os.MkdirAll(to, 0o755); err != nil { //nolint:gosec // See above.
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(recorded)) {
		if err := reportNewKeys(out, name, pinned[name], recorded[name]); err != nil {
			return err
		}

		raw := recorded[name]

		if partial && pinned[name] != nil {
			if raw, err = client.MergeRecordings(pinned[name], raw); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}

		if err := os.WriteFile(filepath.Join(to, name), raw, 0o644); err != nil { //nolint:gosec // A committed fixture, readable like the rest of the checkout.
			return err
		}
	}

	_, err = fmt.Fprintf(out, "pinned %d recordings\n", len(recorded))

	return err
}

// readRecordings returns the recordings in dir that are pinned, by file name,
// with one line ending at the end and none of Windows'.
func readRecordings(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	recordings := map[string][]byte{}

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || skip.MatchString(name) {
			continue
		}

		raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // A directory the operator names.
		if err != nil {
			return nil, err
		}

		recordings[name] = append(bytes.TrimRight(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), "\n"), '\n')
	}

	return recordings, nil
}

// reportNewKeys prints the reply keys raw has and pinned, nil for a new
// recording, does not.
func reportNewKeys(out io.Writer, name string, pinned, raw []byte) error {
	before := map[string]bool{}

	if pinned != nil {
		var err error
		if before, err = dsmtest.ResponseKeys(pinned); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	now, err := dsmtest.ResponseKeys(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	for _, key := range slices.Sorted(maps.Keys(now)) {
		if !before[key] {
			if _, err := fmt.Fprintf(out, "new key in %s: %s\n", name, key); err != nil {
				return err
			}
		}
	}

	return nil
}

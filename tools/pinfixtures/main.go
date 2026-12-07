// Command pinfixtures copies reply-shape recordings from a live acceptance
// run (SYNOLOGY_RECORD_SHAPES) into internal/dsm/testdata, where the offline
// contract tests compare the fake DSM against them.
//
// It leaves out SYNO.API.Info, whose reply lists every package installed on
// the DSM it came from, and session errors (106, 107, 119), which a live run
// may or may not meet. It lists pinned recordings the run did not produce.
//
//	go run ./tools/pinfixtures -from <recordings>
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var skip = regexp.MustCompile(`^SYNO\.API\.Info\.|\.err-(106|107|119)\.json$`)

func main() {
	from := flag.String("from", "", "directory a live run recorded reply shapes into")
	to := flag.String("to", filepath.Join("internal", "dsm", "testdata", "7.4.1-90080u2"), "fixture directory")
	flag.Parse()

	if *from == "" {
		fmt.Fprintln(os.Stderr, "usage: pinfixtures -from <recordings> [-to <fixtures>]")
		os.Exit(2)
	}

	if err := pin(*from, *to); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func pin(from, to string) error {
	recorded, err := os.ReadDir(from)
	if err != nil {
		return err
	}

	// Pinned fixtures are committed source files, readable like the rest of the
	// checkout.
	if err := os.MkdirAll(to, 0o755); err != nil { //nolint:gosec // See above.
		return err
	}

	produced := map[string]bool{}

	for _, e := range recorded {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || skip.MatchString(name) {
			continue
		}

		raw, err := os.ReadFile(filepath.Join(from, name)) //nolint:gosec // The recordings directory the operator names with -from.
		if err != nil {
			return err
		}

		raw = append(bytes.TrimRight(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), "\n"), '\n')

		if err := os.WriteFile(filepath.Join(to, name), raw, 0o644); err != nil { //nolint:gosec // A committed fixture, readable like the rest of the checkout.
			return err
		}

		produced[name] = true
		fmt.Println("pinned", name)
	}

	pinned, err := os.ReadDir(to)
	if err != nil {
		return err
	}

	for _, e := range pinned {
		if !produced[e.Name()] {
			fmt.Println("not recorded in this run:", e.Name())
		}
	}

	return nil
}

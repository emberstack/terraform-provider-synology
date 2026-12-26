package provider_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// constructor is a function that returns a resource, data source or action.
var constructor = regexp.MustCompile(`^New(\w+?)(Resource|DataSource|Action)$`)

// sharedFiles hold several types on purpose: the container power actions
// differ in one word.
var sharedFiles = map[string]bool{"action_container_power.go": true}

// Every type is built in a file named after it: resource_<type>.go,
// data_source_<type>.go or action_<name>.go. Underscores do not count, as Go
// names do not show where an initialism ends.
func TestConstructorsLiveInTheirOwnFiles(t *testing.T) {
	t.Parallel()

	prefix := map[string]string{"Resource": "resource", "DataSource": "datasource", "Action": "action"}
	found := 0

	err := filepath.WalkDir(filepath.Join("..", "service"), func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return err
		}

		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		for _, decl := range parsed.Decls {
			f, ok := decl.(*ast.FuncDecl)
			if !ok || f.Recv != nil || f.Type.Params.NumFields() != 0 {
				continue
			}

			m := constructor.FindStringSubmatch(f.Name.Name)
			if m == nil {
				continue
			}

			found++

			want := prefix[m[2]] + strings.ToLower(m[1])
			if got := strings.ReplaceAll(strings.TrimSuffix(filepath.Base(file), ".go"), "_", ""); got != want && !sharedFiles[filepath.Base(file)] {
				t.Errorf("%s is in %s; give it a file of its own, named after its type", f.Name.Name, filepath.ToSlash(file))
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if found == 0 {
		t.Error("no constructors found; the test looks in the wrong place")
	}
}

var (
	// registration is a line of the provider's list of families.
	registration = regexp.MustCompile(`(?m)^\t(\w+)\.Family,$`)
	// familyRow is a row of the family table in the architecture document:
	// the family, then its resources, data sources and actions.
	familyRow = regexp.MustCompile("(?m)^\\| `(\\w+)` \\|([^|]*)\\|([^|]*)\\|([^|]*)\\|\r?$")
	tableType = regexp.MustCompile("`(synology_\\w+)`")
)

// The family table in design/architecture.md is the one list of types kept by
// hand: it names every family the provider registers, and every type under its
// family and kind.
func TestFamilyTable(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile("provider.go")
	if err != nil {
		t.Fatal(err)
	}

	names, families := registration.FindAllStringSubmatch(string(source), -1), provider.Families()
	if len(names) != len(families) {
		t.Fatalf("%d families in provider.go and %d registered; the test reads the list wrong", len(names), len(families))
	}

	doc, err := os.ReadFile(filepath.Join("..", "..", "design", "architecture.md"))
	if err != nil {
		t.Fatal(err)
	}

	_, table, found := strings.Cut(string(doc), "| Family | Resources | Data sources | Actions |")
	if !found {
		t.Fatal("design/architecture.md has no family table; the test looks for its header")
	}

	table, _, _ = strings.Cut(table, "\n#")

	listed := func(cell string) []string {
		var types []string
		for _, m := range tableType.FindAllStringSubmatch(cell, -1) {
			types = append(types, m[1])
		}

		slices.Sort(types)

		return types
	}

	rows := map[string]familyTypes{}

	for _, row := range familyRow.FindAllStringSubmatch(table, -1) {
		if _, twice := rows[row[1]]; twice {
			t.Errorf("the table has two rows for %s", row[1])
		}

		rows[row[1]] = familyTypes{resources: listed(row[2]), dataSources: listed(row[3]), actions: listed(row[4])}
	}

	for i, m := range names {
		name, want := m[1], typesOf(families[i])

		got, ok := rows[name]
		if !ok {
			t.Errorf("the table has no row for %s", name)
			continue
		}

		delete(rows, name)

		for kind, types := range map[string][2][]string{
			"resources":    {got.resources, want.resources},
			"data sources": {got.dataSources, want.dataSources},
			"actions":      {got.actions, want.actions},
		} {
			if !slices.Equal(types[0], types[1]) {
				t.Errorf("%s, %s: the table lists %q, the provider registers %q", name, kind, types[0], types[1])
			}
		}
	}

	for name := range rows {
		t.Errorf("the table has a row for %s, which the provider does not register", name)
	}
}

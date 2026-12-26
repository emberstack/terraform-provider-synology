package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// serveProviderEnv makes the test binary serve the provider, as the released
// binary does, when Terraform starts it.
const serveProviderEnv = "TFTEST_SERVE_PROVIDER"

// TestMain lets the test binary stand in for the provider's own, so a test can
// run the Terraform CLI without a build to point it at.
func TestMain(m *testing.M) {
	if os.Getenv(serveProviderEnv) == "" {
		os.Exit(m.Run())
	}

	if err := providerserver.Serve(context.Background(), provider.New("test"), providerserver.ServeOpts{Address: provider.Address}); err != nil {
		log.Fatal(err)
	}
}

// familyTypes are the names of the types a family registers, sorted.
type familyTypes struct {
	resources, dataSources, actions []string
}

func typesOf(f kit.Family) familyTypes {
	ctx := context.Background()

	var types familyTypes

	for _, newResource := range f.Resources {
		meta := &resource.MetadataResponse{}
		newResource().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: provider.TypeName}, meta)
		types.resources = append(types.resources, meta.TypeName)
	}

	for _, newDataSource := range f.DataSources {
		meta := &datasource.MetadataResponse{}
		newDataSource().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: provider.TypeName}, meta)
		types.dataSources = append(types.dataSources, meta.TypeName)
	}

	for _, newAction := range f.Actions {
		meta := &action.MetadataResponse{}
		newAction().Metadata(ctx, action.MetadataRequest{ProviderTypeName: provider.TypeName}, meta)
		types.actions = append(types.actions, meta.TypeName)
	}

	slices.Sort(types.resources)
	slices.Sort(types.dataSources)
	slices.Sort(types.actions)

	return types
}

// resourceAttributeNames returns the top-level attributes and blocks of every
// resource, by type.
func resourceAttributeNames() map[string][]string {
	names := map[string][]string{}

	for _, fam := range provider.Families() {
		for _, newResource := range fam.Resources {
			r := newResource()

			meta := &resource.MetadataResponse{}
			r.Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: provider.TypeName}, meta)

			resp := &resource.SchemaResponse{}
			r.Schema(context.Background(), resource.SchemaRequest{}, resp)

			names[meta.TypeName] = append(slices.Collect(maps.Keys(resp.Schema.Attributes)), slices.Collect(maps.Keys(resp.Schema.Blocks))...)
		}
	}

	return names
}

// examplesDir is where the documentation's configurations are.
var examplesDir = filepath.Join("..", "..", "examples")

// Every type has its examples, in a folder named after it, and no folder is
// left of a type that is gone. The files are those the documentation shows.
func TestEveryTypeHasExamples(t *testing.T) {
	t.Parallel()

	var all familyTypes

	for _, fam := range provider.Families() {
		types := typesOf(fam)
		all.resources = append(all.resources, types.resources...)
		all.dataSources = append(all.dataSources, types.dataSources...)
		all.actions = append(all.actions, types.actions...)
	}

	for kind, tc := range map[string]struct{ types, files []string }{
		"resources":    {all.resources, []string{"import-by-identity.tf", "import-by-string-id.tf", "resource.tf"}},
		"data-sources": {all.dataSources, []string{"data-source.tf"}},
		"actions":      {all.actions, []string{"action.tf"}},
	} {
		slices.Sort(tc.types)

		folders := entries(t, filepath.Join(examplesDir, kind))
		if !slices.Equal(folders, tc.types) {
			t.Errorf("examples/%s: without a folder %q, without a type %q", kind, missingFrom(folders, tc.types), missingFrom(tc.types, folders))
		}

		for _, folder := range folders {
			if files := entries(t, filepath.Join(examplesDir, kind, folder)); !slices.Equal(files, tc.files) {
				t.Errorf("examples/%s/%s holds %q, want %q", kind, folder, files, tc.files)
			}
		}
	}
}

// entries returns the names in dir, sorted.
func entries(t *testing.T, dir string) []string {
	t.Helper()

	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}

	return names
}

// missingFrom returns what want holds and have does not.
func missingFrom(have, want []string) []string {
	var missing []string

	for _, v := range want {
		if !slices.Contains(have, v) {
			missing = append(missing, v)
		}
	}

	return missing
}

// What an example refers to and does not hold.
var (
	declaration = regexp.MustCompile(`(?m)^resource\s+"(\w+)"\s+"(\w+)"`)
	variable    = regexp.MustCompile(`(?m)^variable\s+"(\w+)"`)
	reference   = regexp.MustCompile(`((?:data|action)\.)?\b(synology_\w+)\.(\w+)(?:\.(\w+))?`)
	fileCall    = regexp.MustCompile(`\bfile(?:base64|sha256)?\("\$\{path\.module\}/[^"]*"\)`)
	importTo    = regexp.MustCompile(`(?m)^(\s*to\s*=\s*)(synology_)`)
)

// stub is an unknown value of any type: it stands in for what an example takes
// from elsewhere, a resource, a file or a variable, and validates anywhere.
const (
	stubResource = "terraform_data.elsewhere"
	stub         = stubResource + ".output"
	stubConfig   = "\nresource \"terraform_data\" \"elsewhere\" {}\n"
)

// Every example is valid: terraform validate checks each against the schema,
// with the types' own validators, and each import against the identity. An
// example stands alone in the documentation, so it may refer to a resource or a
// file it does not show; those are replaced by stub.
func TestExamplesAreValid(t *testing.T) {
	t.Parallel()

	providerBlock, err := os.ReadFile(filepath.Join(examplesDir, "provider", "provider.tf")) //nolint:gosec // The repository's own example.
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	write := func(text string, name ...string) {
		t.Helper()

		file := filepath.Join(append([]string{root}, name...)...)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(text), 0o600); err != nil { //nolint:gosec // The test's own temporary folder.
			t.Fatal(err)
		}
	}

	attributes := resourceAttributeNames()
	required := "terraform {\n  required_providers {\n    synology = { source = \"" + provider.Address + "\" }\n  }\n}\n" + stubConfig

	var modules strings.Builder

	// The import blocks, by the file they are in.
	imports := map[string]*strings.Builder{"import-by-string-id.tf": {}, "import-by-identity.tf": {}}

	// Every folder becomes a module, so one run validates them all; only the
	// root module may hold import blocks.
	for _, kind := range []string{"resources", "data-sources", "actions"} {
		for _, folder := range entries(t, filepath.Join(examplesDir, kind)) {
			module := kind + "-" + folder
			fmt.Fprintf(&modules, "\nmodule %q {\n  source = \"./%s\"\n", module, module)
			write(required, module, "required.tf")

			for _, file := range entries(t, filepath.Join(examplesDir, kind, folder)) {
				raw, err := os.ReadFile(filepath.Join(examplesDir, kind, folder, file)) //nolint:gosec // The repository's own examples.
				if err != nil {
					t.Fatal(err)
				}

				if blocks := imports[file]; blocks != nil {
					blocks.WriteString(importTo.ReplaceAllString(string(raw), "${1}module."+module+".${2}") + "\n")
					continue
				}

				for _, v := range variable.FindAllStringSubmatch(string(raw), -1) {
					fmt.Fprintf(&modules, "  %s = %s\n", v[1], stub)
				}

				write(standAlone(t, kind+"/"+folder+"/"+file, string(raw), attributes), module, file)
			}

			modules.WriteString("}\n")
		}
	}

	write(string(providerBlock)+stubConfig+modules.String(), "main.tf")

	run := terraformHere(t, root)
	if out, err := run("get"); err != nil {
		t.Fatalf("terraform get: %v\n%s", err, out)
	}

	// Both runs report what is wrong outside the import blocks; once is enough.
	seen := map[string]bool{}

	for file, blocks := range imports {
		write(blocks.String(), "imports.tf")

		out, runErr := run("validate", "-json")

		var result struct {
			Valid       bool `json:"valid"`
			Diagnostics []struct {
				Severity, Summary, Detail string
				Range                     struct {
					Filename string
					Start    struct{ Line int }
				}
				Snippet struct{ Context, Code string }
			} `json:"diagnostics"`
		}
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("terraform validate: %v, %v\n%s", runErr, err, out)
		}

		for _, d := range result.Diagnostics {
			where := filepath.ToSlash(d.Range.Filename)
			if where == "imports.tf" {
				where = file + " files, joined"
			}

			text := fmt.Sprintf("%s, line %d: %s: %s\n%s: %s", where, d.Range.Start.Line, d.Summary, d.Detail, d.Snippet.Context, d.Snippet.Code)
			if d.Severity == "error" && !seen[text] {
				t.Error(text)
			}

			seen[text] = true
		}

		if !result.Valid && !t.Failed() {
			t.Errorf("terraform validate (with %s) fails and does not say why:\n%s", file, out)
		}
	}
}

// standAlone returns the example text with stub for every resource it refers to
// and does not hold, and for every file it reads. The type and the attribute of
// such a reference are checked here, as Terraform no longer sees them.
func standAlone(t *testing.T, name, text string, attributes map[string][]string) string {
	t.Helper()

	declared := map[string]bool{}
	for _, d := range declaration.FindAllStringSubmatch(text, -1) {
		declared[d[1]+"."+d[2]] = true
	}

	lines := strings.Split(fileCall.ReplaceAllString(text, stub), "\n")

	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}

		lines[i] = reference.ReplaceAllStringFunc(line, func(ref string) string {
			m := reference.FindStringSubmatch(ref)
			if m[1] != "" || declared[m[2]+"."+m[3]] {
				return ref
			}

			names, ok := attributes[m[2]]
			if !ok || (m[4] != "" && !slices.Contains(names, m[4])) {
				t.Errorf("examples/%s, line %d: %s names no resource type or attribute the provider has", name, i+1, ref)
			}

			if m[4] == "" {
				return stubResource // The whole resource, as in depends_on.
			}

			return stub
		})
	}

	return strings.Join(lines, "\n")
}

// terraformHere returns a function that runs the Terraform CLI in dir, with
// this test binary as the provider, and returns what it writes to its standard
// output; an error holds what it wrote to the other. The provider sees no
// SYNOLOGY_* variable of the shell's.
func terraformHere(t *testing.T, dir string) func(args ...string) (string, error) {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	name := "terraform-provider-synology"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	plugins := t.TempDir()
	copyFile(t, self, filepath.Join(plugins, name))

	rc := filepath.Join(plugins, "dev.tfrc")
	if err := os.WriteFile(rc, []byte("provider_installation {\n  dev_overrides {\n    \""+provider.Address+"\" = \""+
		filepath.ToSlash(plugins)+"\"\n  }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		// Windows compares names without case.
		name, _, _ := strings.Cut(strings.ToUpper(entry), "=")
		return name == "TF_ACC" || strings.HasPrefix(name, "SYNOLOGY_")
	})
	env = append(env, "TF_CLI_CONFIG_FILE="+rc, serveProviderEnv+"=1", "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1")

	return func(args ...string) (string, error) {
		var stderr strings.Builder

		cmd := exec.CommandContext(t.Context(), "terraform", args...) //nolint:gosec // The Terraform CLI, with the test's own arguments.
		cmd.Dir, cmd.Env, cmd.Stderr = dir, env, &stderr

		out, err := cmd.Output()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, stderr.String())
		}

		return string(out), err
	}
}

// copyFile copies the program at from to to.
func copyFile(t *testing.T, from, to string) {
	t.Helper()

	in, err := os.Open(from) //nolint:gosec // The test binary itself.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700) //nolint:gosec // The test's own temporary folder.
	if err != nil {
		t.Fatal(err)
	}

	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		t.Fatal(err)
	}
}

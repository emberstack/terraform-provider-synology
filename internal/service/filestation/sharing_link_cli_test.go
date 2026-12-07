package filestation_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// Runs the real Terraform CLI (human output) against the fake, with
// the provider binary from REVIEW_PROVIDER_DIR as a dev override, and reports
// whether the sharing link's id (a bearer secret) appears in the output of
// apply and of a later plan's refresh.
func TestFileStationSharingLinkIDInCLIOutput(t *testing.T) {
	dir := os.Getenv("REVIEW_PROVIDER_DIR")
	if dir == "" {
		t.Skip("set REVIEW_PROVIDER_DIR to the folder holding terraform-provider-synology.exe")
	}

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")

	work := t.TempDir()
	rc := filepath.Join(work, "dev.tfrc")
	rcText := "provider_installation {\n  dev_overrides {\n    \"" + provider.Address + "\" = \"" + filepath.ToSlash(dir) + "\"\n  }\n  direct {}\n}\n"

	if err := os.WriteFile(rc, []byte(rcText), 0o600); err != nil { //nolint:gosec // The test's own temporary folder.
		t.Fatal(err)
	}

	cfg := `terraform {
  required_providers {
    synology = { source = "` + provider.Address + `" }
  }
}
` + linkConfig(f, "  public = true")

	if err := os.WriteFile(filepath.Join(work, "main.tf"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(), "TF_CLI_CONFIG_FILE="+rc, "TF_IN_AUTOMATION=1", "NO_COLOR=1")
	for k, v := range acctest.FakeEnv(f) {
		env = append(env, k+"="+v)
	}

	run := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "terraform", args...) //nolint:gosec // The Terraform CLI under test, with the test's own arguments.
		cmd.Dir, cmd.Env = work, env

		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("terraform %v: %v\n%s", args, err, out)
		}

		return string(out)
	}

	apply := run("apply", "-auto-approve", "-no-color")
	plan := run("plan", "-no-color")

	ids := f.LinkIDs()
	if len(ids) != 1 {
		t.Fatalf("links: %d", len(ids))
	}

	for name, out := range map[string]string{"apply": apply, "plan": plan} {
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "synology_filestation_sharing_link") {
				t.Logf("%s: %s", name, strings.ReplaceAll(line, ids[0], "<LINK-ID>"))
			}
		}

		if strings.Contains(out, ids[0]) {
			t.Errorf("terraform %s printed the sharing link's id", name)
		}
	}
}

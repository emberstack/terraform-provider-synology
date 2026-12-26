package acctest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// EnvProviderDir names the folder holding a built provider binary, for the tests
// that run the real Terraform CLI. They are skipped without it.
const EnvProviderDir = "SYNOLOGY_TEST_PROVIDER_DIR"

// TerraformCLI writes config, provider block included, to a new folder and
// returns a function that runs the real Terraform CLI there, with the provider
// binary from EnvProviderDir and f's credentials, and returns its output. A
// leading "NAME=value" argument sets an environment variable for that run.
//
// The provider sees no SYNOLOGY_* variable of the shell's: one could point it
// at another DSM, or change how it behaves.
func TerraformCLI(t *testing.T, f *dsmfake.Fake, config string) func(args ...string) (string, error) {
	t.Helper()

	dir := os.Getenv(EnvProviderDir)
	if dir == "" {
		t.Skip("set " + EnvProviderDir + " to the folder holding the built terraform-provider-synology binary")
	}

	work := t.TempDir()

	write := func(name, text string) string {
		file := filepath.Join(work, name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil { //nolint:gosec // The test's own temporary folder.
			t.Fatal(err)
		}

		return file
	}

	rc := write("dev.tfrc", `provider_installation {
  dev_overrides {
    "`+provider.Address+`" = "`+filepath.ToSlash(dir)+`"
  }
  direct {}
}
`)
	write("main.tf", `terraform {
  required_providers {
    synology = { source = "`+provider.Address+`" }
  }
}
`+config)

	env := append(withoutProviderEnv(os.Environ()), "TF_CLI_CONFIG_FILE="+rc, "TF_IN_AUTOMATION=1", "NO_COLOR=1")
	for name, value := range FakeEnv(f) {
		env = append(env, name+"="+value)
	}

	return func(args ...string) (string, error) {
		cmdEnv := append([]string(nil), env...)

		for len(args) > 0 && strings.Contains(args[0], "=") && !strings.HasPrefix(args[0], "-") {
			cmdEnv = append(cmdEnv, args[0])
			args = args[1:]
		}

		cmd := exec.CommandContext(t.Context(), "terraform", args...) //nolint:gosec // The Terraform CLI under test, with the test's own arguments.
		cmd.Dir, cmd.Env = work, cmdEnv

		out, err := cmd.CombinedOutput()

		return string(out), err
	}
}

// withoutProviderEnv returns environ without the provider's variables and the
// switch for acceptance tests.
func withoutProviderEnv(environ []string) []string {
	var kept []string

	for _, entry := range environ {
		// Windows compares names without case.
		name, _, _ := strings.Cut(strings.ToUpper(entry), "=")
		if name != "TF_ACC" && !strings.HasPrefix(name, "SYNOLOGY_") {
			kept = append(kept, entry)
		}
	}

	return kept
}

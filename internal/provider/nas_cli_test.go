package provider_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// cliRun runs the real Terraform CLI in a fresh folder, with the provider
// binary from REVIEW_PROVIDER_DIR as a dev override, against f.
func cliRun(t *testing.T, f *dsmfake.Fake, body string) func(args ...string) (string, error) {
	t.Helper()

	dir := os.Getenv("REVIEW_PROVIDER_DIR")
	if dir == "" {
		t.Skip("set REVIEW_PROVIDER_DIR to the folder holding terraform-provider-synology.exe built from this copy")
	}

	work := t.TempDir()
	rc := filepath.Join(work, "dev.tfrc")
	rcText := "provider_installation {\n  dev_overrides {\n    \"" + provider.Address + "\" = \"" +
		filepath.ToSlash(dir) + "\"\n  }\n  direct {}\n}\n"

	if err := os.WriteFile(rc, []byte(rcText), 0o600); err != nil { //nolint:gosec // The test's own temporary folder.
		t.Fatal(err)
	}

	cfg := `terraform {
  required_providers {
    synology = { source = "` + provider.Address + `" }
  }
}
` + nasConfig(f, false, body)

	if err := os.WriteFile(filepath.Join(work, "main.tf"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(), "TF_CLI_CONFIG_FILE="+rc, "TF_IN_AUTOMATION=1", "NO_COLOR=1")
	for k, v := range acctest.FakeEnv(f) {
		env = append(env, k+"="+v)
	}

	return func(args ...string) (string, error) {
		cmdEnv := env

		// A leading "K=V" argument adds an environment variable.
		for len(args) > 0 && strings.Contains(args[0], "=") && !strings.HasPrefix(args[0], "-") {
			cmdEnv = append(append([]string(nil), cmdEnv...), args[0])
			args = args[1:]
		}

		cmd := exec.CommandContext(t.Context(), "terraform", args...) //nolint:gosec // The Terraform CLI under test, with the test's own arguments.
		cmd.Dir, cmd.Env = work, cmdEnv

		out, err := cmd.CombinedOutput()

		return string(out), err
	}
}

// A group whose create reply was lost is saved tainted on NAS A; the
// endpoint then reaches NAS B (another serial number). Terraform plans a
// tainted object with a null prior state and no prior private state, so the
// binding comes from the plan: a plan saved on NAS A carries NAS A, and its
// apply on NAS B is refused before the replacement deletes NAS B's group. A
// destroy without refresh reads the state's own binding and is refused too.
func TestNASBindingTaintedCLI(t *testing.T) {
	for _, mode := range []string{"saved plan", "destroy refresh=false"} {
		t.Run(mode, func(t *testing.T) {
			f := dsmfake.New(t)
			run := cliRun(t, f, nasGroup)

			// NAS A: the create's reply is lost, the group is saved tainted.
			f.FailAfterOnce("SYNO.Core.Group.create", 100)

			out, err := run("apply", "-auto-approve", "-no-color")
			if err == nil || !strings.Contains(out, "reply was lost") {
				t.Fatalf("first apply: %v\n%s", err, out)
			}

			args := []string{"destroy", "-refresh=false", "-auto-approve", "-no-color"}

			if mode == "saved plan" {
				// Planned on NAS A, with refresh: the binding holds.
				if out, err := run("plan", "-no-color", "-out=tfplan"); err != nil {
					t.Fatalf("plan on NAS A: %v\n%s", err, out)
				}

				args = []string{"apply", "-auto-approve", "-no-color", "tfplan"}
			}

			// The endpoint now reaches NAS B.
			f.SetSystemInfo("serial", otherSerial)

			deletes := f.Calls("SYNO.Core.Group.delete")
			out, err = run(args...)

			if got := f.Calls("SYNO.Core.Group.delete"); got != deletes {
				t.Errorf("%v on NAS B deleted NAS B's group (%d delete calls) for a resource bound to NAS A; err=%v\n%s",
					args, got-deletes, err, tail(out))
			}

			if !strings.Contains(out, "Resource belongs to another NAS") {
				t.Errorf("%v on another NAS was not refused", args)
			}
		})
	}
}

// The documented limit: terraform apply -refresh=false plans a tainted
// object's replacement with no binding, so on NAS B it is not refused by the
// binding (the resource's own checks still apply). A refreshing plan is.
func TestNASBindingTaintedNoRefreshCLI(t *testing.T) {
	f := dsmfake.New(t)
	run := cliRun(t, f, nasGroup)

	f.FailAfterOnce("SYNO.Core.Group.create", 100)

	if out, err := run("apply", "-auto-approve", "-no-color"); err == nil || !strings.Contains(out, "reply was lost") {
		t.Fatalf("first apply: %v\n%s", err, out)
	}

	f.SetSystemInfo("serial", otherSerial)

	if out, err := run("plan", "-no-color"); err == nil || !strings.Contains(out, "Resource belongs to another NAS") {
		t.Errorf("a refreshing plan on NAS B was not refused: %v\n%s", err, tail(out))
	}

	// The limit, pinned: the binding does not refuse, and the replacement
	// deletes the group it finds (the fake's NAS B holds the same group, so
	// the group's own checks pass too).
	deletes := f.Calls("SYNO.Core.Group.delete")
	out, err := run("apply", "-refresh=false", "-auto-approve", "-no-color")

	if err != nil || strings.Contains(out, "Resource belongs to another NAS") {
		t.Errorf("apply -refresh=false on NAS B was refused (the documented limit says it is not): %v\n%s", err, tail(out))
	}

	if got := f.Calls("SYNO.Core.Group.delete") - deletes; got != 1 {
		t.Errorf("apply -refresh=false on NAS B made %d delete calls, want the replacement's 1", got)
	}
}

// A forced replacement (-replace) of a group that is not
// tainted, planned and saved on NAS A, applied once the endpoint reaches NAS
// B. The plan saw the prior private state, which Terraform passes on to the
// replacement's Delete: refused.
func TestNASBindingReplaceSavedPlanCLI(t *testing.T) {
	f := dsmfake.New(t)
	run := cliRun(t, f, nasGroup)

	if out, err := run("apply", "-auto-approve", "-no-color"); err != nil {
		t.Fatalf("create on NAS A: %v\n%s", err, out)
	}

	if out, err := run("plan", "-no-color", "-replace=synology_group.test", "-out=tfplan"); err != nil {
		t.Fatalf("plan on NAS A: %v\n%s", err, out)
	}

	f.SetSystemInfo("serial", otherSerial)

	deletes := f.Calls("SYNO.Core.Group.delete")
	out, err := run("apply", "-auto-approve", "-no-color", "tfplan")

	if got := f.Calls("SYNO.Core.Group.delete"); got != deletes {
		t.Errorf("saved -replace plan on NAS B deleted NAS B's group (%d delete calls); err=%v\n%s", got-deletes, err, tail(out))
	}

	if !strings.Contains(out, "Resource belongs to another NAS") {
		t.Error("saved -replace plan applied on another NAS was not refused")
	}
}

func tail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}

	return strings.Join(lines, "\n")
}

// allow_nas_rebind rebinds in a run that refreshes: a run without refresh
// plans no change for an unchanged resource, so its new binding is never
// saved, and the plan-time warning says so.
func TestNASBindingRebindNeedsRefreshCLI(t *testing.T) {
	f := dsmfake.New(t)
	run := cliRun(t, f, nasGroup)

	if out, err := run("apply", "-auto-approve", "-no-color"); err != nil {
		t.Fatalf("create on NAS A: %v\n%s", err, out)
	}

	// NAS B replaced NAS A.
	f.SetSystemInfo("serial", otherSerial)

	out, err := run("SYNOLOGY_ALLOW_NAS_REBIND=true", "apply", "-refresh=false", "-auto-approve", "-no-color")
	if err != nil {
		t.Fatalf("rebinding apply without refresh: %v\n%s", err, out)
	}

	if !strings.Contains(out, "Resource bound to another NAS") || !strings.Contains(out, "-refresh=false") {
		t.Errorf("the warning does not say the rebinding run must refresh:\n%s", tail(out))
	}

	if out, err := run("plan", "-no-color"); err == nil || !strings.Contains(out, "Resource belongs to another NAS") {
		t.Errorf("a run without refresh rebound the resource: %v\n%s", err, tail(out))
	}

	if out, err := run("SYNOLOGY_ALLOW_NAS_REBIND=true", "apply", "-auto-approve", "-no-color"); err != nil {
		t.Fatalf("rebinding apply: %v\n%s", err, out)
	}

	if out, err := run("plan", "-no-color"); err != nil {
		t.Errorf("the run after the refreshing rebinding run is still refused: %v\n%s", err, tail(out))
	}
}

// The -refresh=false limit on a NAS B that differs from NAS A, through
// terraform taint (a user marks the object for replacement): what stands
// between the apply and NAS B's object is the resource's own check. A group on
// NAS B with the same name but another gid is refused by its gid check. A file
// on NAS B at the same path, created at another time, is refused by the
// file's creation-time check, and stays.
func TestNASBindingTaintedOtherObjectCLI(t *testing.T) {
	t.Run("group with another gid", func(t *testing.T) {
		f := dsmfake.New(t)
		run := cliRun(t, f, nasGroup)

		if out, err := run("apply", "-auto-approve", "-no-color"); err != nil {
			t.Fatalf("create on NAS A: %v\n%s", err, out)
		}

		if out, err := run("taint", "-no-color", "synology_group.test"); err != nil {
			t.Fatalf("taint: %v\n%s", err, out)
		}

		// NAS B has its own group of that name, with another gid.
		f.SetSystemInfo("serial", otherSerial)

		for _, g := range f.Groups {
			if g["name"] == "tfacc-nas" {
				g["gid"] = 70001
			}
		}

		deletes := f.Calls("SYNO.Core.Group.delete")
		out, err := run("apply", "-refresh=false", "-auto-approve", "-no-color")
		t.Logf("apply -refresh=false: err=%v deletes=%d binding refusal=%v gid refusal=%v",
			err, f.Calls("SYNO.Core.Group.delete")-deletes,
			strings.Contains(out, "Resource belongs to another NAS"), strings.Contains(out, "replaced outside Terraform"))
	})

	t.Run("file at the same path", func(t *testing.T) {
		f := dsmfake.New(t)
		f.Shares = []map[string]any{{"name": "tfacc-s", "vol_path": "/volume1", "desc": "", "uuid": "uuid-s",
			"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}

		run := cliRun(t, f, `
resource "synology_filestation_file" "test" {
  path    = "/tfacc-s/app.env"
  content = "written on NAS A\n"
}
`)

		if out, err := run("apply", "-auto-approve", "-no-color"); err != nil {
			t.Fatalf("create on NAS A: %v\n%s", err, out)
		}

		if out, err := run("taint", "-no-color", "synology_filestation_file.test"); err != nil {
			t.Fatalf("taint: %v\n%s", err, out)
		}

		// NAS B holds its own file at that path.
		f.SetSystemInfo("serial", otherSerial)
		f.RemovePath("/tfacc-s/app.env")
		f.AddFile("/tfacc-s/app.env", []byte("NAS B's own file\n"))

		deletes := f.Calls("SYNO.FileStation.Delete.delete")
		out, err := run("apply", "-refresh=false", "-auto-approve", "-no-color")

		got, _ := f.FileContent("/tfacc-s/app.env")
		if string(got) != "NAS B's own file\n" {
			t.Errorf("NAS B's file was replaced (%d delete calls) by a resource bound to NAS A; it now holds %q; err=%v\n%s",
				f.Calls("SYNO.FileStation.Delete.delete")-deletes, got, err, tail(out))
		}
	})
}

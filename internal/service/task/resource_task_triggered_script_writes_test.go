package task_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// triggeredScriptBody is a boot-up task named name with the given script
// lines.
func triggeredScriptBody(f *dsmfake.Fake, name, script string) string {
	return triggeredConfig(f, strings.Replace(triggeredBody(name, f.Username, "bootup", "", ""), `  script  = ""`, script, 1))
}

// A switch to a write-only script that DSM stored, while another setting did
// not show, saves the version and never the script.
func TestTaskTriggeredScriptWriteOnlyNotShown(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	writeOnly := triggeredScriptBody(f, "tfacc-two", "  script_wo = \"echo SECRET-TOKEN-43\"\n  script_wo_version = 1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             triggeredGone(f, "tfacc-two"),
		Steps: []resource.TestStep{
			{Config: triggeredScriptBody(f, "tfacc-two", `  script = "true"`)},
			{
				PreConfig:   f.StaleEnableAfterWrite,
				Config:      writeOnly,
				ExpectError: regexp.MustCompile(`did not show`),
			},
			{
				PreConfig:    f.ClearTaskFaults,
				RefreshState: true,
				Check: resource.ComposeTestCheckFunc(noSecret(triggeredAddr, "SECRET-TOKEN-43"),
					resource.TestCheckResourceAttr(triggeredAddr, "script_wo_version", "1")),
			},
			{Config: writeOnly, Check: noSecret(triggeredAddr, "SECRET-TOKEN-43")},
		},
	})
}

// A switch to a write-only script whose reply was lost, with reads busy
// afterwards, keeps the script out of state and sends it again.
func TestTaskTriggeredScriptWriteOnlyLostReply(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	writeOnly := triggeredScriptBody(f, "tfacc-two", "  script_wo = \"echo SECRET-TOKEN-43\"\n  script_wo_version = 1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{Config: triggeredScriptBody(f, "tfacc-two", `  script = "true"`)},
			{
				PreConfig: func() {
					f.FailAfterOnce("SYNO.Core.EventScheduler.set", 117)
					f.BusyTaskReadsAfterWrite(0)
				},
				Config:      writeOnly,
				ExpectError: regexp.MustCompile(`Updating DSM triggered task`),
			},
			{
				PreConfig:          f.ClearTaskFaults,
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              noSecret(triggeredAddr, "SECRET-TOKEN-43"),
			},
			{
				Config: writeOnly,
				Check: resource.ComposeTestCheckFunc(noSecret(triggeredAddr, "SECRET-TOKEN-43"),
					resource.TestCheckResourceAttr(triggeredAddr, "script_wo_version", "1")),
			},
		},
	})
}

// DSM runs a task owned by uid 0 as root, whatever name goes with it, so
// changing or running it needs allow_root_tasks.
func TestTaskTriggeredScriptUID0IsRoot(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.AddTriggeredTask("tfacc-uid0", "admin", "0", "true")

	imported := triggeredConfig(f, `  name    = "tfacc-uid0"
  owner   = "admin"
  event   = "bootup"
  enabled = false
  script  = "echo changed"
`) + `
import {
  to = synology_task_triggered_script.test
  id = "tfacc-uid0"
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			// Refused at plan time already.
			{Config: imported, PlanOnly: true, ExpectError: regexp.MustCompile(`Root tasks are not allowed`)},
			{Config: imported, ExpectError: regexp.MustCompile(`Root tasks are not allowed`)},
		},
	})

	for _, m := range []string{"SYNO.Core.EventScheduler.set", "SYNO.Core.EventScheduler.Root.set"} {
		if n := f.Calls(m); n != 0 {
			t.Errorf("%s sent %d times without allow_root_tasks", m, n)
		}
	}
}

// A triggered task of another operation type is never imported, changed or
// deleted.
func TestTaskTriggeredScriptRefusesOtherOperations(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.AddTriggeredTask("tfacc-svc", f.Username, "1026", "true")
	f.SetTriggeredOperation("tfacc-svc", "service", "{}")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{{
			Config: triggeredConfig(f, triggeredBody("tfacc-svc", f.Username, "bootup", "true", "")) + `
import {
  to = synology_task_triggered_script.test
  id = "tfacc-svc"
}
`,
			ExpectError: regexp.MustCompile(`not a user-defined script`),
		}},
	})

	f2 := taskFake(t)
	config := triggeredConfig(f2, triggeredBody("tfacc-op", f2.Username, "bootup", "true", ""))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f2, "scripts"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Changed in DSM into another kind of task: refused.
				PreConfig:   func() { f2.SetTriggeredOperation("tfacc-op", "service", "{}") },
				Config:      config,
				ExpectError: regexp.MustCompile(`not a user-defined script`),
			},
			{
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`not a user-defined script`),
			},
			{
				PreConfig: func() { f2.SetTriggeredOperation("tfacc-op", "script", "true") },
				Config:    config,
			},
		},
	})

	for _, m := range []string{"SYNO.Core.EventScheduler.set", "SYNO.Core.EventScheduler.delete"} {
		if n := f.Calls(m); n != 0 {
			t.Errorf("%s sent %d times for a task of another operation type", m, n)
		}
	}

	if n := f2.Calls("SYNO.Core.EventScheduler.set"); n != 0 {
		t.Errorf("a task of another operation type was written %d times", n)
	}
}

// Update and Delete check the operation type themselves: an update or
// destroy planned without a refresh never reads the task first, and would
// otherwise turn another kind of task into a script or delete it.
func TestTaskTriggeredScriptRefusesOtherOperationsWithoutRefresh(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := triggeredScriptBody(f, "tfacc-op", `  script = "true"`)

	// untouched checks that the task of another operation type was neither
	// written nor deleted.
	untouched := func() {
		for _, m := range []string{"SYNO.Core.EventScheduler.set", "SYNO.Core.EventScheduler.Root.set", "SYNO.Core.EventScheduler.delete"} {
			if n := f.Calls(m); n != 0 {
				t.Errorf("%s sent %d times for a task of another operation type", m, n)
			}
		}

		if task := f.TriggeredTask("tfacc-op"); task == nil || task["operation_type"] != "service" {
			t.Errorf("the task of another operation type is gone or changed: %v", task)
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		// Plans never refresh, so nothing reads the task before Update or
		// Delete do.
		AdditionalCLIOptions: &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		CheckDestroy:         triggeredGone(f, "tfacc-op"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { f.SetTriggeredOperation("tfacc-op", "service", "{}") },
				Config:      triggeredScriptBody(f, "tfacc-op", `  script = "echo changed"`),
				ExpectError: regexp.MustCompile(`not\s+a\s+user-defined\s+script`),
			},
			{
				PreConfig:   untouched,
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`not\s+a\s+user-defined\s+script`),
			},
			{
				// A script again: the destroy at the end goes ahead.
				PreConfig: func() {
					untouched()
					f.SetTriggeredOperation("tfacc-op", "script", "true")
				},
				Config: config,
			},
		},
	})
}

// Root spelt otherwise, or an owner with surrounding spaces, is refused.
func TestTaskTriggeredScriptOwnerSpelling(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	for _, tc := range []struct{ owner, want string }{
		{"ROOT", `Write root in lower case`},
		{f.Username + " ", `without surrounding spaces`},
	} {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f, "scripts", "root"),
				Steps: []resource.TestStep{{
					Config:      triggeredConfig(f, triggeredBody("tfacc-o", tc.owner, "bootup", "true", "")),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// A switch to a write-only script DSM acknowledged but did not show keeps
// the script out of state also when DSM applies it later.
func TestTaskTriggeredScriptWriteOnlyAppliedLate(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{Config: triggeredScriptBody(f, "tfacc-two", `  script = "true"`)},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.EventScheduler.set") },
				Config:      triggeredScriptBody(f, "tfacc-two", "  script_wo = \"echo SECRET-TOKEN-43\"\n  script_wo_version = 1"),
				ExpectError: regexp.MustCompile(`did not show`),
			},
			{
				PreConfig:          func() { f.SetTriggeredScript("tfacc-two", "echo SECRET-TOKEN-43") },
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              noSecret(triggeredAddr, "SECRET-TOKEN-43"),
			},
		},
	})
}

// Update checks DSM's uid for the task again before writing: when the plan's
// read of it failed, only the apply sees that DSM runs the task as root.
func TestTaskTriggeredScriptUID0IsRootAtApply(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	lists := 0

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		// Plans never refresh, so the only reads before Update are the
		// plan's and the apply's ModifyPlan.
		AdditionalCLIOptions: &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		CheckDestroy:         triggeredGone(f, "tfacc-uid0"),
		Steps: []resource.TestStep{
			{Config: triggeredScriptBody(f, "tfacc-uid0", `  script = "true"`)},
			{
				PreConfig: func() {
					f.SetTriggeredOwner("tfacc-uid0", "0", f.Username)
					f.FailOnce("SYNO.Core.EventScheduler.list", 117)
					f.FailOnce("SYNO.Core.EventScheduler.list", 117)
					lists = f.Calls("SYNO.Core.EventScheduler.list")
				},
				Config:      triggeredScriptBody(f, "tfacc-uid0", `  script = "echo changed"`),
				ExpectError: regexp.MustCompile(`Root tasks are not allowed`),
			},
			{
				// Both ModifyPlan reads failed and Update's answered.
				PreConfig: func() {
					if n := f.Calls("SYNO.Core.EventScheduler.list") - lists; n != 3 {
						t.Errorf("the change read the triggered tasks %d times, want 3", n)
					}
				},
				Config: triggeredScriptBody(f, "tfacc-uid0", `  script = "true"`),
			},
		},
	})

	for _, m := range []string{"SYNO.Core.EventScheduler.set", "SYNO.Core.EventScheduler.Root.set"} {
		if n := f.Calls(m); n != 0 {
			t.Errorf("%s sent %d times without allow_root_tasks", m, n)
		}
	}
}

// DSM stores whatever uid a write sends, so a task is taken as written only
// when it shows the owner's uid too.
func TestTaskTriggeredScriptOwnerUIDMustShow(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.Users = append(f.Users, map[string]any{"name": "tfacc-owner", "uid": 1027, "description": "", "email": "", "expired": "normal"})

	body := func(owner string) string {
		return triggeredConfig(f, triggeredBody("tfacc-own", owner, "bootup", "true", ""))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             triggeredGone(f, "tfacc-own"),
		Steps: []resource.TestStep{
			{Config: body(f.Username)},
			{
				PreConfig:   f.KeepTriggeredOwnerUID,
				Config:      body("tfacc-owner"),
				ExpectError: regexp.MustCompile(`did not show`),
			},
		},
	})
}

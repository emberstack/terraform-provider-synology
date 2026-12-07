package task_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// noSecret checks that no attribute of addr in state holds secret.
func noSecret(addr, secret string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs := s.RootModule().Resources[addr]
		if rs == nil {
			return fmt.Errorf("%s is not in state", addr)
		}

		for k, v := range rs.Primary.Attributes {
			if strings.Contains(v, secret) {
				return fmt.Errorf("the write-only script is in state as %s (version %q)", k, rs.Primary.Attributes["script_wo_version"])
			}
		}

		return nil
	}
}

// writeOnlyBody is weeklyBody with the script sent write-only.
func writeOnlyBody(name, owner, script string, version int) string {
	return strings.Replace(weeklyBody(name, owner, "", ""), `  script  = ""`,
		fmt.Sprintf("  script_wo = %q\n  script_wo_version = %d", script, version), 1)
}

const secretScript = "echo SECRET-TOKEN-42"

// A switch to a write-only script that DSM stored, while another setting did
// not show, saves the version and never the script.
func TestTaskScheduledScriptWriteOnlyNotShown(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{Config: scheduledConfig(f, weeklyBody("tfacc-wo", f.Username, "true", ""))},
			{
				PreConfig:   f.StaleEnableAfterWrite,
				Config:      scheduledConfig(f, writeOnlyBody("tfacc-wo", f.Username, secretScript, 1)),
				ExpectError: regexp.MustCompile(`did not show`),
			},
			{
				PreConfig:    f.ClearTaskFaults,
				RefreshState: true,
				// DSM shows the script sent, so its version is saved.
				Check: resource.ComposeTestCheckFunc(noSecret(scheduledAddr, "SECRET-TOKEN-42"),
					resource.TestCheckResourceAttr(scheduledAddr, "script_wo_version", "1")),
			},
			{
				Config: scheduledConfig(f, writeOnlyBody("tfacc-wo", f.Username, secretScript, 1)),
				Check:  noSecret(scheduledAddr, "SECRET-TOKEN-42"),
			},
		},
	})
}

// A switch to a write-only script whose reply was lost, with reads busy
// afterwards, keeps the script out of state and sends it again.
func TestTaskScheduledScriptWriteOnlyLostReply(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, writeOnlyBody("tfacc-wo", f.Username, secretScript, 1))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{Config: scheduledConfig(f, weeklyBody("tfacc-wo", f.Username, "true", ""))},
			{
				PreConfig: func() {
					f.FailAfterOnce("SYNO.Core.TaskScheduler.set", 117)
					f.BusyTaskReadsAfterWrite(0)
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`Updating DSM scheduled task`),
			},
			{
				// The version was not saved, so the script is sent again.
				PreConfig:          f.ClearTaskFaults,
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              noSecret(scheduledAddr, "SECRET-TOKEN-42"),
			},
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(noSecret(scheduledAddr, "SECRET-TOKEN-42"),
					resource.TestCheckResourceAttr(scheduledAddr, "script_wo_version", "1")),
			},
		},
	})
}

// A switch back to a plain script that DSM ignores keeps the secret DSM still
// holds out of state.
func TestTaskScheduledScriptWriteOnlyToPlainIgnored(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{Config: scheduledConfig(f, writeOnlyBody("tfacc-wo", f.Username, secretScript, 1))},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.TaskScheduler.set") },
				Config:      scheduledConfig(f, weeklyBody("tfacc-wo", f.Username, "true", "")),
				ExpectError: regexp.MustCompile(`did not show`),
			},
			{
				// The plain script is planned again.
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeTestCheckFunc(noSecret(scheduledAddr, "SECRET-TOKEN-42"),
					resource.TestCheckResourceAttr(scheduledAddr, "script_wo_version", "1")),
			},
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-wo", f.Username, "true", "")),
				Check:  noSecret(scheduledAddr, "SECRET-TOKEN-42"),
			},
		},
	})
}

// A rename DSM stored while another setting did not show is saved, so the
// task is not refused afterwards as replaced outside Terraform.
func TestTaskScheduledScriptRenameNotShown(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-p2"),
		Steps: []resource.TestStep{
			{Config: scheduledConfig(f, weeklyBody("tfacc-p1", f.Username, "true", ""))},
			{
				PreConfig:   f.StaleEnableAfterWrite,
				Config:      scheduledConfig(f, weeklyBody("tfacc-p2", f.Username, "true", "")),
				ExpectError: regexp.MustCompile(`did not show`),
			},
			{PreConfig: f.ClearTaskFaults, RefreshState: true},
			{Config: scheduledConfig(f, weeklyBody("tfacc-p2", f.Username, "true", ""))},
		},
	})
}

// A rename whose reply was lost, with reads busy afterwards, leaves the next
// read to take the name DSM shows under the id, once.
func TestTaskScheduledScriptRenameLostReply(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, weeklyBody("tfacc-new", f.Username, "true", ""))

	var id int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-new"),
		Steps: []resource.TestStep{
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-old", f.Username, "true", "")),
				Check:  func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-old")[0]; return nil },
			},
			{
				PreConfig: func() {
					f.FailAfterOnce("SYNO.Core.TaskScheduler.set", 117)
					f.BusyTaskReadsAfterWrite(0)
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`Updating DSM scheduled task`),
			},
			{
				// DSM answers again: the task Terraform renamed is kept.
				PreConfig: f.ClearTaskFaults,
				Config:    config,
				Check:     resource.TestCheckResourceAttr(scheduledAddr, "name", "tfacc-new"),
			},
			{
				// The binding was used up: a rename in DSM is refused again.
				PreConfig:   func() { f.RenameScheduledTask(id, "tfacc-other") },
				Config:      config,
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{PreConfig: func() { f.RenameScheduledTask(id, "tfacc-new") }, Config: config},
		},
	})
}

// A create whose read-back showed the task and then failed saves the task as
// tainted, so the next apply replaces it instead of refusing it as a task
// that already exists.
func TestTaskScheduledScriptCreateReadFails(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, weeklyBody("tfacc-cr", f.Username, "true", ""))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-cr"),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.StaleEnableAfterWrite()
					// The first read (list and get) answers; then DSM is busy.
					f.BusyTaskReadsAfterWrite(2)
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`Reading DSM scheduled task after create`),
			},
			{
				PreConfig: f.ClearTaskFaults,
				Config:    config,
				Check:     scheduledIs(f, "tfacc-cr", func(map[string]any) error { return nil }),
			},
		},
	})

	if n := f.Calls("SYNO.Core.TaskScheduler.delete"); n != 2 {
		t.Fatalf("delete sent %d times, want 2: the tainted task, then the destroy", n)
	}
}

// A create no read showed names the id to import the task by.
func TestTaskScheduledScriptCreateUnread(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.BusyTaskReadsAfterWrite(0) },
			Config:      scheduledConfig(f, weeklyBody("tfacc-un", f.Username, "true", "")),
			ExpectError: regexp.MustCompile(`(?s)not saved to state.*id\s+=\s+"1"`),
		}},
	})

	f.ClearTaskFaults()

	if ids := f.ScheduledTaskIDs("tfacc-un"); len(ids) != 1 {
		t.Fatalf("tasks named tfacc-un: %v", ids)
	}
}

// Values DSM cannot keep as configured are refused before anything is sent:
// empty schedule values read back as null, padded addresses read back
// trimmed, and root spelt otherwise would run as root unnoticed.
func TestTaskScheduledScriptRefusesUnstorable(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	for _, tc := range []struct{ body, want string }{
		{scheduleBody("tfacc-e", f.Username, "    frequency    = \"daily\"\n    days_of_week = []\n    hour         = 3"), `days_of_week must not be empty`},
		{scheduleBody("tfacc-e", f.Username, "    frequency      = \"weekly\"\n    days_of_week   = [\"monday\"]\n    weeks_of_month = []\n    hour           = 3"),
			`weeks_of_month must not be empty`},
		{scheduleBody("tfacc-e", f.Username, "    frequency = \"daily\"\n    date      = \"\"\n    hour      = 3"), `date must not be empty`},
		{weeklyBody("tfacc-e", f.Username, "true", "  notification = {\n    emails = [\" a@example.com\"]\n  }\n"), `surrounding spaces`},
		{weeklyBody("tfacc-e", "Root", "true", ""), `Write root in lower case`},
		{weeklyBody("tfacc-e", " root", "true", ""), `without surrounding spaces`},
	} {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f, "scripts", "root"),
				Steps: []resource.TestStep{{
					Config:      scheduledConfig(f, tc.body),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// A switch to a write-only script DSM acknowledged but did not show keeps
// the script out of state also when DSM applies it later.
func TestTaskScheduledScriptWriteOnlyAppliedLate(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	var id int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-wo", f.Username, "true", "")),
				Check:  func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-wo")[0]; return nil },
			},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.TaskScheduler.set") },
				Config:      scheduledConfig(f, writeOnlyBody("tfacc-wo", f.Username, secretScript, 1)),
				ExpectError: regexp.MustCompile(`did not show`),
			},
			{
				PreConfig:          func() { f.SetScheduledScript(id, secretScript) },
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              noSecret(scheduledAddr, "SECRET-TOKEN-42"),
			},
		},
	})
}

// A rename DSM acknowledged but showed only later is taken from DSM by the
// next read.
func TestTaskScheduledScriptRenameAppliedLate(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	var id int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-late"),
		Steps: []resource.TestStep{
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-early", f.Username, "true", "")),
				Check:  func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-early")[0]; return nil },
			},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.TaskScheduler.set") },
				Config:      scheduledConfig(f, weeklyBody("tfacc-late", f.Username, "true", "")),
				ExpectError: regexp.MustCompile(`did not show`),
			},
			{
				PreConfig: func() { f.RenameScheduledTask(id, "tfacc-late") },
				Config:    scheduledConfig(f, weeklyBody("tfacc-late", f.Username, "true", "")),
				Check:     resource.TestCheckResourceAttr(scheduledAddr, "name", "tfacc-late"),
			},
		},
	})
}

// A rename by Terraform that DSM never confirmed binds to the name DSM shows
// only on a refresh. An update or destroy planned without one is refused
// when another name is under the id, so it never writes to or deletes a task
// that took the id since.
func TestTaskScheduledScriptRenamePendingNeedsRefresh(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, weeklyBody("tfacc-new", f.Username, "true", ""))

	var (
		id   int64
		sets int
	)

	// untouched checks that the task now under the id was neither changed
	// nor deleted.
	untouched := func() {
		if ids := f.ScheduledTaskIDs("tfacc-other"); len(ids) != 1 || ids[0] != id {
			t.Errorf("the task under id %d is gone or renamed: tasks named tfacc-other %v", id, ids)
		}

		if n := f.Calls("SYNO.Core.TaskScheduler.set"); n != sets {
			t.Errorf("%d set calls reached DSM for the task under id %d", n-sets, id)
		}

		if n := f.Calls("SYNO.Core.TaskScheduler.delete"); n != 0 {
			t.Errorf("%d delete calls reached DSM for the task under id %d", n, id)
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		// Plans never refresh, so nothing reads the task before Update or
		// Delete do.
		AdditionalCLIOptions: &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		CheckDestroy:         scheduledGone(f, "tfacc-new"),
		Steps: []resource.TestStep{
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-old", f.Username, "true", "")),
				Check:  func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-old")[0]; return nil },
			},
			{
				PreConfig: func() {
					f.FailAfterOnce("SYNO.Core.TaskScheduler.set", 117)
					f.BusyTaskReadsAfterWrite(0)
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`Updating DSM scheduled task`),
			},
			{
				PreConfig: func() {
					f.ClearTaskFaults()
					f.RenameScheduledTask(id, "tfacc-other")
					sets = f.Calls("SYNO.Core.TaskScheduler.set")
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)replaced\s+outside\s+Terraform.*never\s+confirmed`),
			},
			{
				PreConfig:   untouched,
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)replaced\s+outside\s+Terraform.*never\s+confirmed`),
			},
			{
				// Once the task under the id has the name in state again,
				// the rename goes ahead.
				PreConfig: func() {
					untouched()
					f.RenameScheduledTask(id, "tfacc-old")
				},
				Config: config,
				Check:  resource.TestCheckResourceAttr(scheduledAddr, "name", "tfacc-new"),
			},
		},
	})
}

// Update checks the owner DSM shows before writing: an update planned without
// a refresh sees only the owner in state, while DSM may run the task as root
// since. The owner is compared without regard to case.
func TestTaskScheduledScriptRootInDSMRefusedAtApply(t *testing.T) {
	t.Parallel()

	for _, owner := range []string{"root", "ROOT"} {
		t.Run(owner, func(t *testing.T) {
			t.Parallel()

			f := taskFake(t)
			config := scheduledConfig(f, weeklyBody("tfacc-root", f.Username, "true", ""))

			var id int64

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				// Plans never refresh, so the owner DSM shows reaches state
				// only through a read the change never makes.
				AdditionalCLIOptions: &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				CheckDestroy:         scheduledGone(f, "tfacc-root"),
				Steps: []resource.TestStep{
					{
						Config: config,
						Check:  func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-root")[0]; return nil },
					},
					{
						PreConfig:   func() { f.SetScheduledOwner(id, owner) },
						Config:      scheduledConfig(f, weeklyBody("tfacc-root", f.Username, "echo changed", "")),
						ExpectError: regexp.MustCompile(`Root\s+tasks\s+are\s+not\s+allowed`),
					},
					{
						PreConfig: func() {
							for _, m := range []string{"SYNO.Core.TaskScheduler.set", "SYNO.Core.TaskScheduler.Root.set"} {
								if n := f.Calls(m); n != 0 {
									t.Errorf("%s sent %d times for a task DSM runs as root", m, n)
								}
							}

							if task := f.ScheduledTask(id); task == nil || task["extra"].(map[string]any)["script"] != "true" {
								t.Errorf("the task DSM runs as root changed: %v", task)
							}

							f.SetScheduledOwner(id, f.Username)
						},
						Config: config,
					},
				},
			})
		})
	}
}

// privateSpy serves a provider and hands report the private state Terraform
// sends with each read of a scheduled task, which is what the last apply
// stored. It serves no actions, list resources or state stores.
type privateSpy struct {
	tfprotov6.ProviderServer
	report func(private []byte)
}

func (s privateSpy) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	if req.TypeName == "synology_task_scheduled_script" {
		s.report(req.Private)
	}

	return s.ProviderServer.ReadResource(ctx, req)
}

// spyPrivate wraps the provider servers of factories in a privateSpy.
func spyPrivate(factories map[string]func() (tfprotov6.ProviderServer, error), report func([]byte)) map[string]func() (tfprotov6.ProviderServer, error) {
	spied := make(map[string]func() (tfprotov6.ProviderServer, error), len(factories))

	for name, factory := range factories {
		spied[name] = func() (tfprotov6.ProviderServer, error) {
			s, err := factory()
			return privateSpy{ProviderServer: s, report: report}, err
		}
	}

	return spied
}

// privateKeys is private state as the framework sends it: a JSON object of
// keys and base64 values.
type privateKeys map[string][]byte

func (p privateKeys) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return p[key], nil
}

// markersIn decodes the provider's markers from private state as Terraform
// sends it.
func markersIn(private []byte) (kit.Markers, error) {
	var keys privateKeys

	if len(private) > 0 {
		if err := json.Unmarshal(private, &keys); err != nil {
			return kit.Markers{}, err
		}
	}

	m, diags := kit.ReadMarkers(context.Background(), keys)
	if diags.ErrorsCount() > 0 || diags.WarningsCount() > 0 {
		return m, fmt.Errorf("unreadable markers: %v", diags)
	}

	return m, nil
}

// A rename DSM refused for certain cannot have taken effect, so it is not
// left pending: when DSM shows another script task under the id since, a
// refresh refuses it as replaced instead of binding to it.
func TestTaskScheduledScriptRenameRefusedIsNotPending(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, weeklyBody("tfacc-new", f.Username, "true", ""))

	const set = "SYNO.Core.TaskScheduler.set"

	var (
		id   int64
		sets int

		mu    sync.Mutex
		watch bool
		reads int
	)

	// While watched, every read of the task must be handed no pending
	// rename.
	report := func(private []byte) {
		mu.Lock()
		defer mu.Unlock()

		if !watch {
			return
		}

		reads++

		if m, err := markersIn(private); err != nil || m.RenamePending {
			t.Errorf("a read after the refused rename was handed markers %+v (%v): the rename is pending", m, err)
		}
	}

	setWatch := func(on bool) {
		mu.Lock()
		defer mu.Unlock()

		watch = on
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: spyPrivate(factories(f, "scripts"), report),
		CheckDestroy:             scheduledGone(f, "tfacc-new"),
		Steps: []resource.TestStep{
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-old", f.Username, "true", "")),
				Check:  func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-old")[0]; return nil },
			},
			{
				PreConfig:   func() { f.FailOnce(set, dsmtask.CodeScheduledFailed) },
				Config:      config,
				ExpectError: regexp.MustCompile(`Updating DSM scheduled task`),
			},
			{
				// DSM gave the id to another script task since. The plan
				// refreshes first, so it fails before anything is applied.
				PreConfig: func() {
					f.RenameScheduledTask(id, "tfacc-other")
					f.SetScheduledScript(id, "echo other")

					sets = f.Calls(set)

					setWatch(true)
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`replaced\s+outside\s+Terraform`),
			},
			{
				PreConfig: func() {
					setWatch(false)

					mu.Lock()
					if reads == 0 {
						t.Error("the refreshing plan read no task")
					}
					mu.Unlock()

					if ids := f.ScheduledTaskIDs("tfacc-other"); len(ids) != 1 || ids[0] != id {
						t.Errorf("the task under id %d is gone or renamed: tasks named tfacc-other %v", id, ids)
					}

					if n := f.Calls(set); n != sets {
						t.Errorf("%d set calls reached DSM for the task under id %d", n-sets, id)
					}

					// The task Terraform manages is back under the id, so
					// the rename goes ahead.
					f.RenameScheduledTask(id, "tfacc-old")
					f.SetScheduledScript(id, "true")
				},
				Config: config,
				Check:  resource.TestCheckResourceAttr(scheduledAddr, "name", "tfacc-new"),
			},
		},
	})
}

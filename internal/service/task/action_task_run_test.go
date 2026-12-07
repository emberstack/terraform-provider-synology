package task_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// runConfig runs the action with config after the trigger's input is
// created or changes.
func runConfig(f *dsmfake.Fake, config, input string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
action "synology_task_run" "this" {
  config {
%s
  }
}

resource "terraform_data" "trigger" {
  input = %q

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.synology_task_run.this]
    }
  }
}
`, config, input))
}

func scheduledRuns(f *dsmfake.Fake, id int64, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.ScheduledTaskRuns(id); n != want {
			return fmt.Errorf("task %d ran %d times, want %d", id, n, want)
		}

		return nil
	}
}

var actionFloor = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)}

func TestTaskRunScheduled(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	ok := f.AddScheduledTask("tfacc-ok", f.Username, "true")
	failing := f.AddScheduledTask("tfacc-fail", f.Username, "exit 3")
	slow := f.AddScheduledTask("tfacc-slow", f.Username, "sleep 1")
	id := func(id int64) string { return fmt.Sprintf("    scheduled_task_id = %d", id) }

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{Config: runConfig(f, id(ok)+"\n    timeouts {\n      invoke = \"1m\"\n    }", "one"), Check: scheduledRuns(f, ok, 1)},
			{Config: runConfig(f, id(slow), "two"), Check: scheduledRuns(f, slow, 1)},
			{Config: runConfig(f, id(failing)+"\n    fail_on_error = false", "three"), Check: scheduledRuns(f, failing, 1)},
			{Config: runConfig(f, id(ok)+"\n    wait = false", "four"), Check: scheduledRuns(f, ok, 2)},
			{
				Config:      runConfig(f, id(failing), "five"),
				ExpectError: regexp.MustCompile(`(?s)The task's script failed.*exit code 3`),
			},
		},
	})

	if n := f.ScheduledTaskRuns(failing); n != 2 {
		t.Fatalf("the failing task ran %d times, want 2", n)
	}
}

// A run whose reply was lost is not sent again: the history shows it ran.
func TestTaskRunLostReply(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	id := f.AddScheduledTask("tfacc-lost", f.Username, "true")

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.FailAfterOnce("SYNO.Core.TaskScheduler.run", 117) },
			Config:    runConfig(f, fmt.Sprintf("    scheduled_task_id = %d", id), "one"),
			Check:     scheduledRuns(f, id, 1),
		}},
	})

	if n := f.Calls("SYNO.Core.TaskScheduler.run"); n != 1 {
		t.Fatalf("run sent %d times, want 1", n)
	}
}

func TestTaskRunTriggered(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.AddTriggeredTask("tfacc-boot", f.Username, "1026", "true")

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{
				Config: runConfig(f, `    triggered_task_name = "tfacc-boot"`, "one"),
				Check: func(*terraform.State) error {
					if n := f.TriggeredTaskRuns("tfacc-boot"); n != 1 {
						return fmt.Errorf("ran %d times", n)
					}

					return nil
				},
			},
			{
				// DSM answers a run of a missing task with success; the
				// provider refuses it first.
				Config:      runConfig(f, `    triggered_task_name = "tfacc-missing"`, "two"),
				ExpectError: regexp.MustCompile(`No such triggered task`),
			},
		},
	})
}

func TestTaskRunRefusals(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	root := f.AddScheduledTask("tfacc-root", "root", "true")
	// DSM matches account names whatever their case.
	upper := f.AddScheduledTask("tfacc-root-upper", "ROOT", "true")

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks: actionFloor,
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: factories(f),
				Config:                   runConfig(f, fmt.Sprintf("    scheduled_task_id = %d", root), "one"),
				ExpectError:              regexp.MustCompile(`Task scripts are not allowed`),
			},
			{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config:                   runConfig(f, fmt.Sprintf("    scheduled_task_id = %d", root), "two"),
				ExpectError:              regexp.MustCompile(`Root tasks are not allowed`),
			},
			{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config:                   runConfig(f, fmt.Sprintf("    scheduled_task_id = %d", upper), "five"),
				ExpectError:              regexp.MustCompile(`Root tasks are not allowed`),
			},
			{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config:                   runConfig(f, `    scheduled_task_id = 1`+"\n"+`    triggered_task_name = "x"`, "four"),
				ExpectError:              regexp.MustCompile(`Set exactly one of`),
			},
			{
				// Last, so the post-test destroy has a valid configuration.
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config:                   runConfig(f, "    scheduled_task_id = 99", "three"),
				ExpectError:              regexp.MustCompile(`No such scheduled task`),
			},
		},
	})

	for _, id := range []int64{root, upper} {
		if n := f.ScheduledTaskRuns(id); n != 0 {
			t.Errorf("a refused run ran the task %d %d times", id, n)
		}
	}
}

// The action runs a task the same configuration manages.
func TestTaskRunManagedTask(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-managed"),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_task_scheduled_script" "test" {
`+weeklyBody("tfacc-managed", f.Username, "true", "")+`
}

action "synology_task_run" "this" {
  config {
    scheduled_task_id = synology_task_scheduled_script.test.id
  }
}

resource "terraform_data" "trigger" {
  input = synology_task_scheduled_script.test.id

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.synology_task_run.this]
    }
  }
}
`),
			Check: func(*terraform.State) error {
				ids := f.ScheduledTaskIDs("tfacc-managed")
				if len(ids) != 1 || f.ScheduledTaskRuns(ids[0]) != 1 {
					return fmt.Errorf("the managed task did not run once")
				}

				return nil
			},
		}},
	})
}

// DSM runs a triggered task owned by uid 0 as root whatever name goes with
// it, so running it needs allow_root_tasks.
func TestTaskRunTriggeredUID0IsRoot(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.AddTriggeredTask("tfacc-uid0", "admin", "0", "true")

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{{
			Config:      runConfig(f, `    triggered_task_name = "tfacc-uid0"`, "one"),
			ExpectError: regexp.MustCompile(`Root tasks are not allowed`),
		}},
	})

	if n := f.TriggeredTaskRuns("tfacc-uid0"); n != 0 {
		t.Fatalf("a task owned by uid 0 ran %d times without allow_root_tasks", n)
	}
}

package task_test

import (
	"fmt"
	"net/http"
	"regexp"
	"sync"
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
	root := f.AddScheduledTask("tfacc-root", "root", "true")
	id := func(id int64) string { return fmt.Sprintf("    scheduled_task_id = %d", id) }

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: runConfig(f, id(ok)+"\n    timeouts {\n      invoke = \"1m\"\n    }", "one"), Check: scheduledRuns(f, ok, 1)},
			{Config: runConfig(f, id(slow), "two"), Check: scheduledRuns(f, slow, 1)},
			{Config: runConfig(f, id(failing)+"\n    fail_on_error = false", "three"), Check: scheduledRuns(f, failing, 1)},
			{Config: runConfig(f, id(ok)+"\n    wait = false", "four"), Check: scheduledRuns(f, ok, 2)},
			{Config: runConfig(f, id(root), "root"), Check: scheduledRuns(f, root, 1)},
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
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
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

// A history read that fails for good after the run has shown is reported as
// what it is, not as a timeout.
func TestTaskRunHistoryFails(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	id := f.AddScheduledTask("tfacc-slow", f.Username, "sleep 1")

	const history = "SYNO.Core.TaskScheduler.get_history_status_list"

	// The read before the run and the first one after it answer; the third
	// fails.
	var once sync.Once

	serve := f.Server.Config.Handler
	f.Server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.Calls(history) == 2 {
			once.Do(func() { f.FailOnce(history, 4801) })
		}

		serve.ServeHTTP(w, r)
	})

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      runConfig(f, fmt.Sprintf("    scheduled_task_id = %d", id), "one"),
			ExpectError: regexp.MustCompile(`The end of the task's run was not seen`),
		}},
	})

	if n := f.ScheduledTaskRuns(id); n != 1 {
		t.Fatalf("the task ran %d times, want 1", n)
	}
}

func TestTaskRunTriggered(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.AddTriggeredTask("tfacc-boot", f.Username, "1026", "true")
	f.AddTriggeredTask("tfacc-root", "root", "0", "true")

	ran := func(name string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if n := f.TriggeredTaskRuns(name); n != 1 {
				return fmt.Errorf("%s ran %d times, want 1", name, n)
			}

			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: runConfig(f, `    triggered_task_name = "tfacc-boot"`, "one"), Check: ran("tfacc-boot")},
			{Config: runConfig(f, `    triggered_task_name = "tfacc-root"`, "root"), Check: ran("tfacc-root")},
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

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      runConfig(f, `    scheduled_task_id = 1`+"\n"+`    triggered_task_name = "x"`, "one"),
				ExpectError: regexp.MustCompile(`Set exactly one of`),
			},
			{
				// Last, so the post-test destroy has a valid configuration.
				Config:      runConfig(f, "    scheduled_task_id = 99", "two"),
				ExpectError: regexp.MustCompile(`No such scheduled task`),
			},
		},
	})
}

// The action runs a task the same configuration manages.
func TestTaskRunManagedTask(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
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

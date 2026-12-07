package task_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	scheduledAddr = "synology_task_scheduled_script.test"
	triggeredAddr = "synology_task_triggered_script.test"
)

// taskFake is a fake DSM where the signed-in account is a local user, as on
// DSM, so triggered tasks can name its uid.
func taskFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})

	return f
}

// factories are provider factories for f with the given execution opt-ins:
// "scripts", "root" or both.
func factories(f *dsmfake.Fake, optIns ...string) map[string]func() (tfprotov6.ProviderServer, error) {
	var extra []string

	for _, o := range optIns {
		switch o {
		case "scripts":
			extra = append(extra, provider.EnvAllowScriptTasks, "true")
		case "root":
			extra = append(extra, provider.EnvAllowRootTasks, "true")
		}
	}

	return acctest.Factories(acctest.FakeEnv(f, extra...))
}

// scheduledConfig is a scheduled script task with the given body lines.
func scheduledConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_task_scheduled_script\" \"test\" {\n"+body+"\n}\n")
}

// weeklyBody is a disabled task named name, owned by owner, running script
// weekly on Monday and Friday at 03:00, plus more lines.
func weeklyBody(name, owner, script, more string) string {
	return fmt.Sprintf(`  name    = %q
  owner   = %q
  enabled = false
  script  = %q
  schedule = {
    frequency    = "weekly"
    days_of_week = ["monday", "friday"]
    hour         = 3
  }
%s`, name, owner, script, more)
}

// scheduleBody is a disabled task named name with the given schedule block
// content.
func scheduleBody(name, owner, schedule string) string {
	return fmt.Sprintf(`  name    = %q
  owner   = %q
  enabled = false
  script  = "true"
  schedule = {
%s
  }
`, name, owner, schedule)
}

func scheduledGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if ids := f.ScheduledTaskIDs(name); len(ids) > 0 {
			return fmt.Errorf("scheduled task %s still exists: %v", name, ids)
		}

		return nil
	}
}

// scheduledIs checks the fake's only task named name with check.
func scheduledIs(f *dsmfake.Fake, name string, check func(map[string]any) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ids := f.ScheduledTaskIDs(name)
		if len(ids) != 1 {
			return fmt.Errorf("%d scheduled tasks named %s, want 1", len(ids), name)
		}

		return check(f.ScheduledTask(ids[0]))
	}
}

func scheduleOf(task map[string]any) map[string]any {
	s, _ := task["schedule"].(map[string]any)
	return s
}

func triggeredConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_task_triggered_script\" \"test\" {\n"+body+"\n}\n")
}

func triggeredGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.TriggeredTask(name) != nil {
			return fmt.Errorf("triggered task %s still exists", name)
		}

		return nil
	}
}

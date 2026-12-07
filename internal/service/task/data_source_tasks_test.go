package task_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func TestTasksDataSource(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.AddScheduledTask("tfacc-b", f.Username, "true")
	f.AddScheduledTask("tfacc-a", "root", "echo a")
	f.AddTriggeredTask("tfacc-boot", f.Username, "1026", "true")

	const all = "data.synology_tasks.all"

	resource.UnitTest(t, resource.TestCase{
		// Data sources need no opt-in.
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_tasks" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(all, "tasks.#", "3"),
				resource.TestCheckResourceAttr(all, "tasks.0.name", "tfacc-boot"),
				resource.TestCheckResourceAttr(all, "tasks.0.type", "event_script"),
				resource.TestCheckResourceAttr(all, "tasks.0.event", "bootup"),
				resource.TestCheckNoResourceAttr(all, "tasks.0.id"),
				resource.TestCheckResourceAttr(all, "tasks.1.name", "tfacc-a"),
				resource.TestCheckResourceAttr(all, "tasks.1.type", "script"),
				resource.TestCheckResourceAttr(all, "tasks.1.owner", "root"),
				resource.TestCheckResourceAttr(all, "tasks.1.id", "2"),
				resource.TestCheckNoResourceAttr(all, "tasks.1.action"),
				resource.TestCheckResourceAttr(all, "tasks.0.action", "User-defined script"),
				resource.TestCheckNoResourceAttr(all, "tasks.1.event"),
				resource.TestCheckResourceAttr(all, "tasks.2.name", "tfacc-b"),
				resource.TestCheckResourceAttr(all, "tasks.2.id", "1"),
				resource.TestCheckResourceAttr(all, "tasks.2.enabled", "false"),
				resource.TestCheckResourceAttr(all, "tasks.2.can_run", "true"),
				resource.TestCheckResourceAttrSet(all, "tasks.2.next_trigger_time"),
				resource.TestCheckNoResourceAttr(all, "tasks.2.script"),
			),
		}},
	})
}

func TestTaskScriptDataSources(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	id := f.AddScheduledTask("tfacc-s", f.Username, "echo s")
	f.AddTriggeredTask("tfacc-t", f.Username, "1026", "echo t")
	f.SetTriggeredDepends("tfacc-t", "tfacc-u")

	const (
		scheduled = "data.synology_task_scheduled_script.s"
		triggered = "data.synology_task_triggered_script.t"
	)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, fmt.Sprintf(`
data "synology_task_scheduled_script" "s" {
  id = %d
}

data "synology_task_triggered_script" "t" {
  name = "tfacc-t"
}
`, id)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scheduled, "name", "tfacc-s"),
					resource.TestCheckResourceAttr(scheduled, "script", "echo s"),
					resource.TestCheckResourceAttr(scheduled, "enabled", "false"),
					resource.TestCheckResourceAttr(scheduled, "schedule.frequency", "weekly"),
					resource.TestCheckResourceAttr(scheduled, "schedule.days_of_week.0", "monday"),
					resource.TestCheckNoResourceAttr(scheduled, "notification"),
					resource.TestCheckResourceAttr(triggered, "event", "bootup"),
					resource.TestCheckResourceAttr(triggered, "script", "echo t"),
					resource.TestCheckResourceAttr(triggered, "depends_on_tasks.0", "tfacc-u"),
					resource.TestCheckResourceAttr(triggered, "owner", f.Username),
				),
			},
			{
				Config:      acctest.FakeConfig(f, `data "synology_task_scheduled_script" "s" { id = 99 }`),
				ExpectError: regexp.MustCompile(`No such scheduled task`),
			},
			{
				Config:      acctest.FakeConfig(f, `data "synology_task_triggered_script" "t" { name = "tfacc-none" }`),
				ExpectError: regexp.MustCompile(`No such triggered task`),
			},
		},
	})
}

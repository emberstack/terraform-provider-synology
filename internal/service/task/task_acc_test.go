package task_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// Acceptance tests create only disabled tfacc- tasks whose scripts exit at
// once ("true", or "exit 3" where a failure is the point). Triggered tasks
// wait for boot or shutdown, which no test causes: their scripts run only
// through the action.

func liveScheduled(body string) string {
	return acctest.LiveConfig("\nresource \"synology_task_scheduled_script\" \"test\" {\n" + body + "\n}\n")
}

// liveID returns the id of the only scheduled task named name.
func liveID(t *testing.T, c *client.Client, name string) int64 {
	t.Helper()

	tasks, err := dsmtask.ScheduledNamed(context.Background(), c, name)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("%d scheduled tasks named %s, %v", len(tasks), name, err)
	}

	return *tasks[0].ID
}

// renameLive renames the task id in DSM, as someone in Control Panel would.
func renameLive(t *testing.T, c *client.Client, id int64, name string) {
	t.Helper()

	ctx := context.Background()

	l, found, err := dsmtask.FindScheduled(ctx, c, id)
	if err != nil || !found {
		t.Fatalf("find %d: %v, %v", id, found, err)
	}

	got, err := dsmtask.GetScheduled(ctx, c, id, dsmtask.RealOwnerOf(l))
	if err != nil || got.Schedule == nil {
		t.Fatalf("get %d: %v", id, err)
	}

	spec := dsmtask.ScheduledSpec{Name: name, Owner: got.Owner, Enabled: got.Enabled, Schedule: *got.Schedule, Script: *got.Script}
	if err := dsmtask.SetScheduled(ctx, c, id, dsmtask.RealOwnerOf(l), spec); err != nil {
		t.Fatalf("rename %d: %v", id, err)
	}
}

func liveScheduledIs(c *client.Client, id *int64, check func(dsmtask.Scheduled) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := dsmtask.GetScheduled(context.Background(), c, *id, "")
		if err != nil {
			return err
		}

		return check(got)
	}
}

// TestAccTaskScheduledScript runs synology_task_scheduled_script through
// every schedule shape, a rename, notification, a write-only script, root
// ownership and back, and changes made in DSM, on a disabled tfacc- task.
func TestAccTaskScheduledScript(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ScheduledTasks)
	name, renamed := acctest.Prefix+token+"-a", acctest.Prefix+token+"-a2"
	me := c.Username()

	var id int64

	schedule := func(s dsmtask.Schedule) resource.TestCheckFunc {
		return liveScheduledIs(c, &id, func(got dsmtask.Scheduled) error {
			if got.Schedule == nil || !got.Schedule.Equal(s) {
				return fmt.Errorf("DSM's schedule = %+v (%v), want %+v", got.Schedule, got.ScheduleErr, s)
			}

			return nil
		})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			for _, n := range []string{name, renamed} {
				if tasks, err := dsmtask.ScheduledNamed(context.Background(), c, n); err != nil || len(tasks) > 0 {
					return fmt.Errorf("scheduled task %s: %d left, %v", n, len(tasks), err)
				}
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: liveScheduled(weeklyBody(name, me, "true", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(*terraform.State) error { id = liveID(t, c, name); return nil },
					stateID(&id),
					resource.TestCheckResourceAttr(scheduledAddr, "enabled", "false"),
					schedule(dsmtask.Schedule{Frequency: "weekly", DaysOfWeek: []string{"monday", "friday"}, DateRepeat: "none", Hour: 3}),
				),
			},
			{
				ResourceName:      scheduledAddr,
				ImportState:       true,
				ImportStateIdFunc: func(*terraform.State) (string, error) { return strconv.FormatInt(id, 10), nil },
				ImportStateVerify: true,
			},
			{
				ResourceName:    scheduledAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// DSM would make a second task of the name; the provider refuses.
				Config: liveScheduled(weeklyBody(name, me, "true", "")) +
					"\nresource \"synology_task_scheduled_script\" \"twin\" {\n" + weeklyBody(name, me, "true", "") + "\n}\n",
				ExpectError: regexp.MustCompile(`Scheduled task already exists`),
			},
			{
				// Still the only task of the name.
				Config: liveScheduled(weeklyBody(name, me, "true", "")),
				Check: func(*terraform.State) error {
					if got := liveID(t, c, name); got != id {
						return fmt.Errorf("the task's id is %d, want %d", got, id)
					}

					return nil
				},
			},
			{
				Config: liveScheduled(scheduleBody(name, me, `    frequency = "daily"
    hour      = 4
    minute    = 30`)),
				Check: schedule(dsmtask.Schedule{Frequency: "daily", DateRepeat: "none", Hour: 4, Minute: 30}),
			},
			{
				Config: liveScheduled(scheduleBody(name, me, `    frequency      = "monthly"
    days_of_week   = ["sunday"]
    weeks_of_month = ["first", "last"]
    hour           = 2
    minute         = 15`)),
				Check: schedule(dsmtask.Schedule{Frequency: "monthly", DaysOfWeek: []string{"sunday"}, WeeksOfMonth: []string{"first", "last"}, DateRepeat: "none", Hour: 2, Minute: 15}),
			},
			{
				Config: liveScheduled(scheduleBody(name, me, `    frequency = "date"
    date      = "2027-01-15"
    hour      = 5
    minute    = 45`)),
				Check: schedule(dsmtask.Schedule{Frequency: "date", Date: "2027-01-15", DateRepeat: "none", Hour: 5, Minute: 45}),
			},
			{
				Config: liveScheduled(scheduleBody(name, me, `    frequency   = "date"
    date        = "2027-03-01"
    date_repeat = "yearly"
    hour        = 5`)),
				Check: schedule(dsmtask.Schedule{Frequency: "date", Date: "2027-03-01", DateRepeat: "yearly", Hour: 5}),
			},
			{
				Config: liveScheduled(scheduleBody(name, me, `    frequency            = "daily"
    hour                 = 0
    repeat_every_minutes = 5
    repeat_until_hour    = 23`)),
				Check: schedule(dsmtask.Schedule{Frequency: "daily", DateRepeat: "none", RepeatMinutes: 5, RepeatUntilHour: 23}),
			},
			{
				Config: liveScheduled(scheduleBody(name, me, `    frequency          = "daily"
    hour               = 1
    repeat_every_hours = 2
    repeat_until_hour  = 21`)),
				Check: schedule(dsmtask.Schedule{Frequency: "daily", DateRepeat: "none", Hour: 1, RepeatHours: 2, RepeatUntilHour: 21}),
			},
			{
				// Renamed in place, with a notification; the id stays. The data
				// source reads the same task.
				Config: liveScheduled(weeklyBody(renamed, me, "true", `  notification = {
    emails        = ["a@example.com", "b@example.com"]
    only_on_error = true
  }
`)) + `
data "synology_task_scheduled_script" "read" {
  id = synology_task_scheduled_script.test.id
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					stateID(&id),
					resource.TestCheckResourceAttr("data.synology_task_scheduled_script.read", "name", renamed),
					resource.TestCheckResourceAttr("data.synology_task_scheduled_script.read", "script", "true"),
					resource.TestCheckResourceAttr("data.synology_task_scheduled_script.read", "schedule.frequency", "weekly"),
					resource.TestCheckResourceAttr("data.synology_task_scheduled_script.read", "notification.emails.#", "2"),
					liveScheduledIs(c, &id, func(got dsmtask.Scheduled) error {
						if got.Name != renamed || !dsmTrue(got.Notify) || deref(got.NotifyMail) != "a@example.com,b@example.com" || !dsmTrue(got.NotifyOnError) {
							return fmt.Errorf("DSM's task = %+v", got)
						}

						return nil
					}),
				),
			},
			{
				// Enabled for one step: the schedule is Monday and Friday at
				// 03:00 and the script exits at once.
				Config: liveScheduled(strings.Replace(weeklyBody(renamed, me, "true", ""), "enabled = false", "enabled = true", 1)),
				Check: liveScheduledIs(c, &id, func(got dsmtask.Scheduled) error {
					if !got.Enabled {
						return fmt.Errorf("DSM's task is disabled")
					}

					return nil
				}),
			},
			{
				// A write-only script, which also disables the task again; the
				// plan afterwards is empty.
				Config: liveScheduled(fmt.Sprintf(`  name              = %q
  owner             = %q
  enabled           = false
  script_wo         = "exit 0"
  script_wo_version = 1
  schedule = {
    frequency    = "weekly"
    days_of_week = ["monday", "friday"]
    hour         = 3
  }
`, renamed, me)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(scheduledAddr, "script"),
					liveScheduledIs(c, &id, func(got dsmtask.Scheduled) error {
						if deref(got.Script) != "exit 0" {
							return fmt.Errorf("DSM's script = %q", deref(got.Script))
						}

						return nil
					}),
				),
			},
			{
				// Owned by root, through .Root with a confirmation, then back
				// to the account through the plain API.
				Config: liveScheduled(weeklyBody(renamed, "root", "true", "")),
				Check:  resource.TestCheckResourceAttr(scheduledAddr, "owner", "root"),
			},
			{
				Config: liveScheduled(weeklyBody(renamed, me, "true", "")),
				Check:  resource.TestCheckResourceAttr(scheduledAddr, "owner", me),
			},
			{
				// Renamed in DSM: the id may have been reused, so it is
				// refused.
				PreConfig:   func() { renameLive(t, c, id, name) },
				Config:      liveScheduled(weeklyBody(renamed, me, "true", "")),
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				PreConfig: func() { renameLive(t, c, id, renamed) },
				Config:    liveScheduled(weeklyBody(renamed, me, "true", "")),
			},
			{
				// Deleted in DSM: created again.
				PreConfig: func() {
					l, _, err := dsmtask.FindScheduled(context.Background(), c, id)
					if err != nil {
						t.Fatal(err)
					}

					if err := dsmtask.DeleteScheduled(context.Background(), c, id, dsmtask.RealOwnerOf(l)); err != nil {
						t.Fatal(err)
					}
				},
				Config: liveScheduled(weeklyBody(renamed, me, "true", "")),
				Check:  func(*terraform.State) error { id = liveID(t, c, renamed); return nil },
			},
		},
	})
}

// TestAccTaskTriggeredScript runs synology_task_triggered_script on disabled
// tfacc- boot-up tasks, one depending on the other, and a shutdown task. No
// event is fired.
func TestAccTaskTriggeredScript(t *testing.T) {
	c, token := acctest.Setup(t, acctest.TriggeredTasks)
	a, b, d := acctest.Prefix+token+"-ea", acctest.Prefix+token+"-eb", acctest.Prefix+token+"-ed"
	me := c.Username()

	config := func(owner, script, more string) string {
		return acctest.LiveConfig(`
resource "synology_task_triggered_script" "first" {
` + triggeredBody(a, me, "bootup", "true", "") + `
}

resource "synology_task_triggered_script" "test" {
` + triggeredBody(b, owner, "bootup", script, `  depends_on_tasks = [synology_task_triggered_script.first.name]
`+more) + `
}

resource "synology_task_triggered_script" "shutdown" {
` + triggeredBody(d, me, "shutdown", "true", "") + `
}

data "synology_task_triggered_script" "read" {
  name = synology_task_triggered_script.test.name
}

data "synology_tasks" "all" {
  depends_on = [synology_task_triggered_script.first, synology_task_triggered_script.test, synology_task_triggered_script.shutdown]
}
`)
	}

	// The task list never shows a script, whatever DSM's summary of a
	// triggered task holds.
	marker := acctest.Prefix + token + "-marker"
	noScript := func(st *terraform.State) error {
		listed, err := dsmtask.List(context.Background(), c)
		if err != nil {
			return err
		}

		for _, l := range listed {
			if l.Name == b {
				t.Logf("DSM lists the triggered task as type %q with an action of %d bytes that quotes the script: %v",
					l.Type, len(deref(l.Action)), strings.Contains(deref(l.Action), marker))
			}
		}

		for k, v := range st.RootModule().Resources["data.synology_tasks.all"].Primary.Attributes {
			if strings.Contains(v, marker) {
				return fmt.Errorf("synology_tasks shows the script in %s", k)
			}
		}

		return nil
	}

	found := func(name string, check func(dsmtask.Triggered) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			got, ok, err := dsmtask.FindTriggered(context.Background(), c, name)
			if err != nil || !ok {
				return fmt.Errorf("triggered task %s: %v, %v", name, ok, err)
			}

			return check(got)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			for _, n := range []string{a, b, d} {
				if _, ok, err := dsmtask.FindTriggered(context.Background(), c, n); err != nil || ok {
					return fmt.Errorf("triggered task %s left: %v, %v", n, ok, err)
				}
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(me, "true", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(triggeredAddr, "depends_on_tasks.0", a),
					resource.TestCheckResourceAttr("data.synology_task_triggered_script.read", "event", "bootup"),
					resource.TestCheckResourceAttr("data.synology_task_triggered_script.read", "depends_on_tasks.0", a),
					resource.TestCheckResourceAttr("data.synology_task_triggered_script.read", "script", "true"),
					resource.TestCheckResourceAttr("data.synology_task_triggered_script.read", "owner", me),
					found(b, func(got dsmtask.Triggered) error {
						if got.Enabled || got.Event != "bootup" || got.Owner != me || len(got.DependsOn) != 1 || got.DependsOn[0] != a {
							return fmt.Errorf("DSM's task = %+v", got)
						}

						return nil
					}),
					found(d, func(got dsmtask.Triggered) error {
						if got.Event != "shutdown" || got.Enabled {
							return fmt.Errorf("DSM's shutdown task = %+v", got)
						}

						return nil
					}),
				),
			},
			{
				ResourceName:      triggeredAddr,
				ImportState:       true,
				ImportStateId:     b,
				ImportStateVerify: true,
			},
			{
				ResourceName:    triggeredAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: config(me, "echo "+marker, ""),
				Check:  noScript,
			},
			{
				Config: config(me, "exit 0", `  notification = {
    emails = ["a@example.com"]
  }
`),
				Check: found(b, func(got dsmtask.Triggered) error {
					if got.Script != "exit 0" || !dsmTrue(got.Notify) || deref(got.NotifyMail) != "a@example.com" {
						return fmt.Errorf("DSM's task = %+v", got)
					}

					return nil
				}),
			},
			{
				Config: config("root", "exit 0", ""),
				Check: found(b, func(got dsmtask.Triggered) error {
					if got.Owner != "root" || got.OwnerUID != dsmtask.RootUID {
						return fmt.Errorf("DSM's owner = %s (%s)", got.Owner, got.OwnerUID)
					}

					return nil
				}),
			},
			{
				Config: config(me, "exit 0", ""),
				Check:  resource.TestCheckResourceAttr(triggeredAddr, "owner", me),
			},
		},
	})
}

// TestAccTaskRun runs a scheduled and a triggered tfacc- task through the
// synology_task_run action, each triggered by a terraform_data resource, and
// a failing one last.
func TestAccTaskRun(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ScheduledTasks, acctest.TriggeredTasks)
	scheduled, triggered := acctest.Prefix+token+"-run", acctest.Prefix+token+"-erun"
	me := c.Username()

	config := func(script string) string {
		return acctest.LiveConfig(`
resource "synology_task_scheduled_script" "test" {
` + weeklyBody(scheduled, me, script, "") + `
}

resource "synology_task_triggered_script" "test" {
` + triggeredBody(triggered, me, "bootup", "true", "") + `
}

action "synology_task_run" "scheduled" {
  config {
    scheduled_task_id = synology_task_scheduled_script.test.id
  }
}

action "synology_task_run" "triggered" {
  config {
    triggered_task_name = synology_task_triggered_script.test.name
  }
}

resource "terraform_data" "trigger" {
  input = synology_task_scheduled_script.test.script

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.synology_task_run.scheduled, action.synology_task_run.triggered]
    }
  }
}
`)
	}

	ran := func(*terraform.State) error {
		ctx := context.Background()

		runs, err := dsmtask.ScheduledRuns(ctx, c, liveID(t, c, scheduled))
		if err != nil || len(runs) != 1 || runs[0].Failed() || runs[0].Running() {
			return fmt.Errorf("scheduled history = %+v, %v", runs, err)
		}

		results, err := dsmtask.TriggeredRuns(ctx, c, triggered)
		if err != nil || len(results) != 1 || results[0].Failed() || results[0].Running() {
			return fmt.Errorf("triggered results = %+v, %v", results, err)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   actionFloor,
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: config("true"), Check: ran},
			{
				Config:      config("exit 3"),
				ExpectError: regexp.MustCompile(`(?s)The task's script failed.*exit code 3`),
			},
		},
	})
}

// TestAccTasksDataSource reads every task and changes nothing.
func TestAccTasksDataSource(t *testing.T) {
	acctest.PreCheck(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`data "synology_tasks" "all" {}`),
			Check:  resource.TestCheckResourceAttrSet("data.synology_tasks.all", "tasks.#"),
		}},
	})
}

// stateID checks the resource's id is *id, read when the check runs.
func stateID(id *int64) resource.TestCheckFunc {
	return func(st *terraform.State) error {
		return resource.TestCheckResourceAttr(scheduledAddr, "id", strconv.FormatInt(*id, 10))(st)
	}
}

func dsmTrue(p *bool) bool { return p != nil && *p }

func deref(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

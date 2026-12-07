package task_test

import (
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func idOf(f *dsmfake.Fake, name string) func(*terraform.State) (string, error) {
	return func(*terraform.State) (string, error) {
		ids := f.ScheduledTaskIDs(name)
		if len(ids) != 1 {
			return "", fmt.Errorf("%d tasks named %s", len(ids), name)
		}

		return strconv.FormatInt(ids[0], 10), nil
	}
}

func TestTaskScheduledScriptLifecycle(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	owner := f.Username

	schedule := func(want map[string]any) resource.TestCheckFunc {
		return scheduledIs(f, "tfacc-a", func(task map[string]any) error {
			got := scheduleOf(task)
			for k, v := range want {
				if fmt.Sprint(got[k]) != fmt.Sprint(v) {
					return fmt.Errorf("schedule %s = %v, want %v (%v)", k, got[k], v, got)
				}
			}

			return nil
		})
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-a"),
		Steps: []resource.TestStep{
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-a", owner, "true", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(scheduledAddr, "id"),
					resource.TestCheckResourceAttr(scheduledAddr, "enabled", "false"),
					resource.TestCheckResourceAttr(scheduledAddr, "script", "true"),
					resource.TestCheckResourceAttr(scheduledAddr, "schedule.days_of_week.#", "2"),
					resource.TestCheckResourceAttr(scheduledAddr, "schedule.minute", "0"),
					resource.TestCheckResourceAttr(scheduledAddr, "schedule.date_repeat", "none"),
					resource.TestCheckNoResourceAttr(scheduledAddr, "schedule.repeat_until_hour"),
					resource.TestCheckNoResourceAttr(scheduledAddr, "notification"),
					schedule(map[string]any{"date_type": 0, "repeat_date": 1002, "week_day": "1,5", "hour": 3, "last_work_hour": 3}),
				),
			},
			{
				ResourceName:      scheduledAddr,
				ImportState:       true,
				ImportStateIdFunc: idOf(f, "tfacc-a"),
				ImportStateVerify: true,
			},
			{
				ResourceName:    scheduledAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: scheduledConfig(f, scheduleBody("tfacc-a", owner, `    frequency = "daily"
    hour      = 4
    minute    = 30`)),
				Check: schedule(map[string]any{"repeat_date": 1001, "week_day": "0,1,2,3,4,5,6", "hour": 4, "minute": 30}),
			},
			{
				Config: scheduledConfig(f, scheduleBody("tfacc-a", owner, `    frequency      = "monthly"
    days_of_week   = ["sunday"]
    weeks_of_month = ["last", "first"]
    hour           = 2`)),
				Check: schedule(map[string]any{"repeat_date": 1003, "week_day": "0", "monthly_week": []any{"first", "last"}}),
			},
			{
				Config: scheduledConfig(f, scheduleBody("tfacc-a", owner, `    frequency   = "date"
    date        = "2027-03-01"
    date_repeat = "yearly"
    hour        = 5`)),
				Check: schedule(map[string]any{"date_type": 1, "date": "2027/3/1", "repeat_date": 2}),
			},
			{
				Config: scheduledConfig(f, scheduleBody("tfacc-a", owner, `    frequency            = "daily"
    hour                 = 0
    repeat_every_minutes = 5
    repeat_until_hour    = 23`)),
				Check: schedule(map[string]any{"repeat_min": 5, "repeat_hour": 0, "last_work_hour": 23}),
			},
			{
				Config: scheduledConfig(f, scheduleBody("tfacc-a", owner, `    frequency          = "daily"
    hour               = 1
    repeat_every_hours = 2
    repeat_until_hour  = 21`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					schedule(map[string]any{"repeat_min": 0, "repeat_hour": 2, "last_work_hour": 21}),
					resource.TestCheckResourceAttr(scheduledAddr, "schedule.repeat_until_hour", "21"),
				),
			},
			{
				// Renamed and enabled in place, with a notification.
				Config: scheduledConfig(f, `  name    = "tfacc-a2"
  owner   = "`+owner+`"
  script  = "echo hi"
  schedule = {
    frequency = "daily"
    hour      = 6
  }
  notification = {
    emails        = ["a@example.com", "b@example.com"]
    only_on_error = true
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scheduledAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(scheduledAddr, "notification.emails.#", "2"),
					scheduledIs(f, "tfacc-a2", func(task map[string]any) error {
						extra, _ := task["extra"].(map[string]any)
						if extra["notify_mail"] != "a@example.com,b@example.com" || extra["notify_if_error"] != true || task["enable"] != true {
							return fmt.Errorf("task = %v", task)
						}

						return nil
					}),
				),
			},
			{
				// A write-only script is sent, kept out of state, and not
				// sent again until its version changes.
				Config: scheduledConfig(f, `  name              = "tfacc-a2"
  owner             = "`+owner+`"
  script_wo         = "echo secret"
  script_wo_version = 1
  schedule = {
    frequency = "daily"
    hour      = 6
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(scheduledAddr, "script"),
					resource.TestCheckNoResourceAttr(scheduledAddr, "script_wo"),
					resource.TestCheckResourceAttr(scheduledAddr, "script_wo_version", "1"),
					scheduledIs(f, "tfacc-a2", func(task map[string]any) error {
						if extra, _ := task["extra"].(map[string]any); extra["script"] != "echo secret" {
							return fmt.Errorf("script = %v", extra["script"])
						}

						return nil
					}),
				),
			},
			{
				// Another write-only value with the same version is not sent.
				Config: scheduledConfig(f, `  name              = "tfacc-a2"
  owner             = "`+owner+`"
  script_wo         = "echo other"
  script_wo_version = 1
  enabled           = false
  schedule = {
    frequency = "daily"
    hour      = 6
  }
`),
				Check: scheduledIs(f, "tfacc-a2", func(task map[string]any) error {
					if extra, _ := task["extra"].(map[string]any); extra["script"] != "echo secret" || task["enable"] != false {
						return fmt.Errorf("task = %v", task)
					}

					return nil
				}),
			},
		},
	})
}

func TestTaskScheduledScriptCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	id := f.AddScheduledTask("tfacc-taken", f.Username, "echo theirs")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{{
			Config:      scheduledConfig(f, weeklyBody("tfacc-taken", f.Username, "true", "")),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+scheduled\s+task\s+named.*import`),
		}},
	})

	if f.Calls("SYNO.Core.TaskScheduler.create") != 0 {
		t.Fatal("a create was sent for a name a task has")
	}

	if extra, _ := f.ScheduledTask(id)["extra"].(map[string]any); extra["script"] != "echo theirs" {
		t.Fatalf("the existing task was changed: %v", extra)
	}
}

// A create whose reply was lost although DSM acted is read back and saved as
// tainted, never sent again; one DSM refused saves nothing.
func TestTaskScheduledScriptCreateOutcomes(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-lost"),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.TaskScheduler.create", 4804) },
				Config:      scheduledConfig(f, weeklyBody("tfacc-lost", f.Username, "true", "")),
				ExpectError: regexp.MustCompile(`could not save\s+the task`),
				Check:       scheduledGone(f, "tfacc-lost"),
			},
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.TaskScheduler.create", 117) },
				Config:      scheduledConfig(f, weeklyBody("tfacc-lost", f.Username, "true", "")),
				ExpectError: regexp.MustCompile(`DSM scheduled task created, but the reply was lost`),
			},
			{
				// Tainted: the next apply replaces it.
				Config:             scheduledConfig(f, weeklyBody("tfacc-lost", f.Username, "true", "")),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})

	if n := f.Calls("SYNO.Core.TaskScheduler.create"); n != 2 {
		t.Fatalf("create sent %d times, want 2", n)
	}
}

func TestTaskScheduledScriptUnconfirmedWrite(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-ign"),
		Steps: []resource.TestStep{
			{Config: scheduledConfig(f, weeklyBody("tfacc-ign", f.Username, "true", ""))},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.TaskScheduler.set") },
				Config:      scheduledConfig(f, weeklyBody("tfacc-ign", f.Username, "echo changed", "")),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{
				// State kept what DSM shows, so the change is planned again.
				Config:             scheduledConfig(f, weeklyBody("tfacc-ign", f.Username, "echo changed", "")),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestTaskScheduledScriptChangedInDSM(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, weeklyBody("tfacc-drift", f.Username, "true", ""))

	var id int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-drift"),
		Steps: []resource.TestStep{
			{Config: config, Check: func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-drift")[0]; return nil }},
			{
				// A script changed in DSM shows as a diff.
				PreConfig:          func() { f.SetScheduledScript(id, "echo edited") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config},
			{
				// A task renamed in DSM, or another under the reused id, is
				// refused.
				PreConfig:   func() { f.RenameScheduledTask(id, "tfacc-other") },
				Config:      config,
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				PreConfig: func() { f.RenameScheduledTask(id, "tfacc-drift") },
				Config:    config,
			},
			{
				// A task deleted in DSM is created again.
				PreConfig:          func() { f.RemoveScheduledTask(id) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config},
		},
	})
}

func TestTaskScheduledScriptOptIns(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		CheckDestroy: scheduledGone(f, "tfacc-gate"),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: factories(f),
				Config:                   scheduledConfig(f, weeklyBody("tfacc-gate", f.Username, "true", "")),
				ExpectError:              regexp.MustCompile(`Task scripts are not allowed`),
			},
			{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config:                   scheduledConfig(f, weeklyBody("tfacc-gate", "root", "true", "")),
				ExpectError:              regexp.MustCompile(`Root tasks are not allowed`),
			},
			{
				// The provider block wins over the environment.
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config: `
provider "synology" {
  endpoint             = "` + f.URL() + `"
  insecure_skip_verify = true
  allow_script_tasks   = false
}
resource "synology_task_scheduled_script" "test" {
` + weeklyBody("tfacc-gate", f.Username, "true", "") + `
}
`,
				ExpectError: regexp.MustCompile(`Task scripts are not allowed`),
			},
			{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config:                   scheduledConfig(f, weeklyBody("tfacc-gate", f.Username, "true", "")),
			},
			{
				// Changing the task needs the opt-in; destroying it does not.
				ProtoV6ProviderFactories: factories(f),
				Config:                   scheduledConfig(f, weeklyBody("tfacc-gate", f.Username, "echo changed", "")),
				ExpectError:              regexp.MustCompile(`Task scripts are not allowed`),
			},
			{
				ProtoV6ProviderFactories: factories(f),
				Config:                   acctest.FakeConfig(f, ""),
			},
		},
	})

	if n := f.Calls("SYNO.Core.TaskScheduler.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

func TestTaskScheduledScriptRoot(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts", "root"),
		CheckDestroy:             scheduledGone(f, "tfacc-root"),
		Steps: []resource.TestStep{
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-root", "root", "true", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scheduledAddr, "owner", "root"),
					func(*terraform.State) error {
						if f.Calls("SYNO.Core.TaskScheduler.Root.create") != 1 || f.Calls("SYNO.Core.User.PasswordConfirm.auth") != 1 {
							return fmt.Errorf("root create not sent through .Root with one confirmation")
						}

						return nil
					},
				),
			},
			{
				// Back to the account through the plain API, without a
				// confirmation.
				Config: scheduledConfig(f, weeklyBody("tfacc-root", f.Username, "true", "")),
				Check: func(*terraform.State) error {
					if f.Calls("SYNO.Core.TaskScheduler.set") != 1 || f.Calls("SYNO.Core.User.PasswordConfirm.auth") != 1 {
						return fmt.Errorf("owner change from root not sent through the plain API")
					}

					return nil
				},
			},
			{
				Config: scheduledConfig(f, weeklyBody("tfacc-root", "root", "true", "")),
				Check: func(*terraform.State) error {
					if f.Calls("SYNO.Core.TaskScheduler.Root.set") != 1 || f.Calls("SYNO.Core.User.PasswordConfirm.auth") != 2 {
						return fmt.Errorf("owner change to root not sent through .Root with a confirmation")
					}

					return nil
				},
			},
			{
				// A refused confirmation sends nothing.
				PreConfig:   func() { f.FailOnce("SYNO.Core.User.PasswordConfirm.auth", 400) },
				Config:      scheduledConfig(f, weeklyBody("tfacc-root", "root", "echo changed", "")),
				ExpectError: regexp.MustCompile(`DSM did not confirm the provider's password`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.TaskScheduler.Root.set"); n != 1 {
		t.Fatalf(".Root set sent %d times, want 1", n)
	}
}

func TestTaskScheduledScriptValidation(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	for _, tc := range []struct {
		body, want string
	}{
		{scheduleBody("tfacc-v", "u", `    frequency = "hourly"
    hour = 1`), `frequency must be one of`},
		{scheduleBody("tfacc-v", "u", `    frequency = "weekly"
    hour = 1`), `days_of_week is required`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    days_of_week = ["monday"]
    hour = 1`), `days_of_week applies to`},
		{scheduleBody("tfacc-v", "u", `    frequency = "weekly"
    days_of_week = ["mon"]
    hour = 1`), `is not a day of the week`},
		{scheduleBody("tfacc-v", "u", `    frequency = "monthly"
    days_of_week = ["monday"]
    hour = 1`), `weeks_of_month is required`},
		{scheduleBody("tfacc-v", "u", `    frequency = "date"
    date = "2027-02-30"
    hour = 1`), `must be a date`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    date_repeat = "yearly"
    hour = 1`), `date_repeat applies to`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 24`), `hour must be 0 to 23`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 1
    repeat_every_minutes = 7
    repeat_until_hour = 5`), `must be one of 1, 5, 10`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 1
    minute = 5
    repeat_every_minutes = 5
    repeat_until_hour = 5`), `must be 0 with repeat_every_minutes`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 1
    repeat_every_minutes = 5
    repeat_every_hours = 2
    repeat_until_hour = 5`), `conflicts with repeat_every_minutes`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 1
    repeat_every_hours = 2
    repeat_until_hour = 4`), `must be one of the repeat hours`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 20
    repeat_every_hours = 4
    repeat_until_hour = 23`), `so that a repeat falls on the same\s+day`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 1
    repeat_every_hours = 2`), `Missing repeat_until_hour`},
		{scheduleBody("tfacc-v", "u", `    frequency = "daily"
    hour = 1
    repeat_until_hour = 3`), `repeat_until_hour without a repeat`},
		{`  name = "tfacc-v"
  owner = "u"
  schedule = { frequency = "daily", hour = 1 }`, `Missing script`},
		{`  name = "tfacc-v"
  owner = "u"
  script = "a"
  script_wo = "b"
  script_wo_version = 1
  schedule = { frequency = "daily", hour = 1 }`, `Conflicting script`},
		{`  name = "tfacc-v"
  owner = "u"
  script_wo = "b"
  schedule = { frequency = "daily", hour = 1 }`, `Missing script_wo_version`},
		{`  name = "tfacc-v"
  owner = "u"
  script = "` + fmt.Sprintf("%08193d", 0) + `"
  schedule = { frequency = "daily", hour = 1 }`, `at most 8192 bytes`},
		{`  name = " "
  owner = "u"
  script = "true"
  schedule = { frequency = "daily", hour = 1 }`, `must not be empty`},
		{`  name = "tfacc-v"
  owner = "u"
  script = "true"
  schedule = { frequency = "daily", hour = 1 }
  notification = { emails = [] }`, `List at least one address`},
		{`  name = "tfacc-v"
  owner = "u"
  script = "true"
  schedule = { frequency = "daily", hour = 1 }
  notification = { emails = ["a@example.com,b@example.com"] }`, `without a comma`},
	} {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Steps: []resource.TestStep{{
					Config:      scheduledConfig(f, tc.body),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

func TestTaskScheduledScriptImportByIDRefusesText(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{{
			Config:        scheduledConfig(f, weeklyBody("tfacc-i", f.Username, "true", "")),
			ResourceName:  scheduledAddr,
			ImportState:   true,
			ImportStateId: "tfacc-i",
			ExpectError:   regexp.MustCompile(`Invalid import ID`),
		}},
	})
}

func TestTaskScheduledScriptDestroy(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, weeklyBody("tfacc-del", f.Username, "true", ""))

	var id int64

	resource.UnitTest(t, resource.TestCase{
		CheckDestroy: scheduledGone(f, "tfacc-del"),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: factories(f, "scripts"),
				Config:                   config,
				Check:                    func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-del")[0]; return nil },
			},
			{
				// Another task under the id is never deleted, and destroying
				// needs no opt-in.
				ProtoV6ProviderFactories: factories(f),
				PreConfig:                func() { f.RenameScheduledTask(id, "tfacc-stranger") },
				Config:                   acctest.FakeConfig(f, ""),
				ExpectError:              regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// A delete whose reply was lost is read back, not sent
				// again.
				PreConfig: func() {
					f.RenameScheduledTask(id, "tfacc-del")
					f.FailAfterOnce("SYNO.Core.TaskScheduler.delete", 117)
				},
				ProtoV6ProviderFactories: factories(f),
				Config:                   acctest.FakeConfig(f, ""),
			},
		},
	})

	if n := f.Calls("SYNO.Core.TaskScheduler.delete"); n != 1 {
		t.Fatalf("delete sent %d times, want 1", n)
	}
}

// A delete DSM answers "no such task" after the task went is done.
func TestTaskScheduledScriptDestroyGone(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{
			{Config: scheduledConfig(f, weeklyBody("tfacc-gone", f.Username, "true", ""))},
			{
				PreConfig: func() {
					f.FailAfterOnce("SYNO.Core.TaskScheduler.delete", 4802)
				},
				Config: acctest.FakeConfig(f, ""),
				Check:  scheduledGone(f, "tfacc-gone"),
			},
		},
	})
}

func TestTaskScheduledScriptOddSchedule(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	config := scheduledConfig(f, weeklyBody("tfacc-odd", f.Username, "true", ""))

	var id int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		CheckDestroy:             scheduledGone(f, "tfacc-odd"),
		Steps: []resource.TestStep{
			{Config: config, Check: func(*terraform.State) error { id = f.ScheduledTaskIDs("tfacc-odd")[0]; return nil }},
			{
				// DSM keeps values its UI never writes; they show as a change
				// the next apply corrects.
				PreConfig:          func() { f.SetScheduledSchedule(id, map[string]any{"hour": float64(24), "repeat_min": float64(7)}) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: scheduledIs(f, "tfacc-odd", func(task map[string]any) error {
					if s := scheduleOf(task); fmt.Sprint(s["hour"], s["repeat_min"]) != "3 0" {
						return fmt.Errorf("schedule = %v", s)
					}

					return nil
				}),
			},
			{
				// A shape the provider has no form for is an error, never a
				// guess.
				PreConfig:   func() { f.SetScheduledSchedule(id, map[string]any{"repeat_date": float64(1009)}) },
				Config:      config,
				ExpectError: regexp.MustCompile(`not one the provider manages: repeat_date 1009`),
			},
			{
				PreConfig: func() { f.SetScheduledSchedule(id, map[string]any{"repeat_date": float64(1002)}) },
				Config:    config,
			},
		},
	})
}

func TestTaskOptInMustBeBoolean(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, "SYNOLOGY_ALLOW_SCRIPT_TASKS", "maybe")),
		Steps: []resource.TestStep{{
			Config:      scheduledConfig(f, weeklyBody("tfacc-b", f.Username, "true", "")),
			ExpectError: regexp.MustCompile(`SYNOLOGY_ALLOW_SCRIPT_TASKS="maybe" is not a boolean`),
		}},
	})
}

// A script known only at apply is checked again before it is sent: DSM loses a
// task whose script is far too long.
func TestTaskScheduledScriptTooLongAtApply(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f, "scripts"),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "terraform_data" "long" {
  input = "`+fmt.Sprintf("%08193d", 0)+`"
}

resource "synology_task_scheduled_script" "test" {
  name   = "tfacc-long"
  owner  = "`+f.Username+`"
  script = terraform_data.long.output
  schedule = {
    frequency = "daily"
    hour      = 1
  }
}
`),
			ExpectError: regexp.MustCompile(`at most 8192`),
		}},
	})

	if n := f.Calls("SYNO.Core.TaskScheduler.create"); n != 0 {
		t.Fatalf("create sent %d times, want 0", n)
	}
}

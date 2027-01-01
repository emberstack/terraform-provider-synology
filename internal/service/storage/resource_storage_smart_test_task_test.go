package storage_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	smartTestAddr = "synology_storage_smart_test_task.test"
	smartTestSet  = "SYNO.Storage.CGI.Smart.Scheduler.set"
)

// smartTestConfig is a test task with the given body lines.
func smartTestConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_storage_smart_test_task\" \"test\" {\n"+body+"\n}\n")
}

// smartTestWeekly is a quick test named name, off, weekly on Monday and
// Friday at 03:00, plus more lines.
func smartTestWeekly(name, more string) string {
	return `  name    = "` + name + `"
  enabled = false
  type    = "quick"
  schedule = {
    frequency    = "weekly"
    days_of_week = ["monday", "friday"]
    hour         = 3
  }
` + more
}

// smartTestScheduled is an extended test named name, on, with the given
// schedule lines.
func smartTestScheduled(name, schedule string) string {
	return `  name = "` + name + `"
  type = "extended"
  schedule = {
` + schedule + `
  }
`
}

// wrapped matches text in a diagnostic, whose lines Terraform wraps.
func wrapped(text string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(text), " ", `\s+`))
}

func smartTestGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if ids := f.SmartTestIDs(name); len(ids) != 0 {
			return fmt.Errorf("test tasks named %s are still there: %v", name, ids)
		}

		return nil
	}
}

// smartTestIs checks the one task named name as the fake holds it: the app
// object's keys, name, enabled and, under schedule, the schedule's keys.
func smartTestIs(f *dsmfake.Fake, name string, want, schedule map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ids := f.SmartTestIDs(name)
		if len(ids) != 1 {
			return fmt.Errorf("%d test tasks named %s", len(ids), name)
		}

		task := f.SmartTest(ids[0])

		for k, v := range want {
			if fmt.Sprint(task[k]) != fmt.Sprint(v) {
				return fmt.Errorf("%s = %v, want %v (%v)", k, task[k], v, task)
			}
		}

		got, _ := task["schedule"].(map[string]any)

		for k, v := range schedule {
			if fmt.Sprint(got[k]) != fmt.Sprint(v) {
				return fmt.Errorf("schedule %s = %v, want %v (%v)", k, got[k], v, got)
			}
		}

		return nil
	}
}

func smartTestID(f *dsmfake.Fake, name string) func(*terraform.State) (string, error) {
	return func(*terraform.State) (string, error) {
		ids := f.SmartTestIDs(name)
		if len(ids) != 1 {
			return "", fmt.Errorf("%d test tasks named %s", len(ids), name)
		}

		return strconv.FormatInt(ids[0], 10), nil
	}
}

func TestStorageSmartTestTaskLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.CheckedEnv(t, f)),
		CheckDestroy:             smartTestGone(f, "tfacc-a2"),
		Steps: []resource.TestStep{
			{
				Config: smartTestConfig(f, smartTestWeekly("tfacc-a", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(smartTestAddr, "id"),
					resource.TestCheckResourceAttr(smartTestAddr, "enabled", "false"),
					resource.TestCheckResourceAttr(smartTestAddr, "type", "quick"),
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.days_of_week.#", "2"),
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.minute", "0"),
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.date_repeat", "none"),
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.repeat_every_hours", "0"),
					resource.TestCheckNoResourceAttr(smartTestAddr, "schedule.date"),
					resource.TestCheckNoResourceAttr(smartTestAddr, "schedule.repeat_until_hour"),
					// The task as Storage Manager's form sends it: a S.M.A.R.T.
					// test of every drive, created under the id "-1".
					smartTestIs(f, "tfacc-a",
						map[string]any{"enabled": false, "id": "-1", "test_type": "smart", "test_style": "quick", "test_range": "all", "adv_test_range": "all", "owner": "root"},
						map[string]any{"date_type": 0, "week_name": "1,5", "hour": 3, "min": 0, "repeat_hour": 0, "repeat_min": 0, "last_work_hour": 3}),
				),
			},
			{
				ResourceName:      smartTestAddr,
				ImportState:       true,
				ImportStateIdFunc: smartTestID(f, "tfacc-a"),
				ImportStateVerify: true,
			},
			{
				ResourceName:    smartTestAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Every day, which Storage Manager calls daily.
				Config: smartTestConfig(f, smartTestScheduled("tfacc-a", `    frequency    = "weekly"
    days_of_week = ["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"]
    hour         = 4
    minute       = 30`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(smartTestAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(smartTestAddr, "type", "extended"),
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.days_of_week.#", "7"),
					smartTestIs(f, "tfacc-a", map[string]any{"enabled": true, "test_style": "extend"},
						map[string]any{"week_name": "0,1,2,3,4,5,6", "hour": 4, "min": 30}),
				),
			},
			{
				Config: smartTestConfig(f, smartTestScheduled("tfacc-a", `    frequency   = "date"
    date        = "2027-03-01"
    date_repeat = "every_3_months"
    hour        = 5`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.date", "2027-03-01"),
					resource.TestCheckNoResourceAttr(smartTestAddr, "schedule.days_of_week"),
					smartTestIs(f, "tfacc-a", nil, map[string]any{"date_type": 1, "date": "2027/3/1", "repeat": 5, "week_name": "0,1,2,3,4,5,6"}),
				),
			},
			{
				Config: smartTestConfig(f, smartTestScheduled("tfacc-a", `    frequency          = "date"
    date               = "2027-03-01"
    hour               = 1
    repeat_every_hours = 2
    repeat_until_hour  = 21`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.repeat_until_hour", "21"),
					resource.TestCheckResourceAttr(smartTestAddr, "schedule.date_repeat", "none"),
					smartTestIs(f, "tfacc-a", nil, map[string]any{"repeat": 0, "repeat_hour": 2, "repeat_min": 0, "last_work_hour": 21}),
				),
			},
			{
				// Renamed and turned off in place: the id stays.
				Config: smartTestConfig(f, smartTestWeekly("tfacc-a2", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(smartTestAddr, "name", "tfacc-a2"),
					resource.TestCheckResourceAttr(smartTestAddr, "type", "quick"),
					smartTestGone(f, "tfacc-a"),
					// A write of an existing task names its id.
					smartTestIs(f, "tfacc-a2", map[string]any{"enabled": false, "id": "1", "test_style": "quick"}, map[string]any{"week_name": "1,5"}),
				),
			},
		},
	})
}

func TestStorageSmartTestTaskValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"empty name":                   {smartTestWeekly(" ", ""), `A task name must not be empty`},
		"unknown type":                 {`  name = "tfacc-v"` + "\n" + `  type = "long"` + "\n  schedule = {\n    frequency = \"weekly\"\n    days_of_week = [\"monday\"]\n    hour = 1\n  }\n", `must be one of`},
		"unknown frequency":            {smartTestScheduled("tfacc-v", "    frequency = \"daily\"\n    hour = 1"), `frequency must be one of weekly, date`},
		"weekly without days":          {smartTestScheduled("tfacc-v", "    frequency = \"weekly\"\n    hour = 1"), `days_of_week is required with frequency weekly`},
		"empty days":                   {smartTestScheduled("tfacc-v", "    frequency = \"weekly\"\n    days_of_week = []\n    hour = 1"), `days_of_week must not be empty`},
		"unknown day":                  {smartTestScheduled("tfacc-v", "    frequency = \"weekly\"\n    days_of_week = [\"funday\"]\n    hour = 1"), `"funday" is not a day of the week`},
		"date with weekly":             {smartTestScheduled("tfacc-v", "    frequency = \"weekly\"\n    days_of_week = [\"monday\"]\n    date = \"2027-03-01\"\n    hour = 1"), `date applies to frequency date only`},
		"repeat with weekly":           {smartTestScheduled("tfacc-v", "    frequency = \"weekly\"\n    days_of_week = [\"monday\"]\n    date_repeat = \"monthly\"\n    hour = 1"), `date_repeat applies to frequency date only`},
		"date without a date":          {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    hour = 1"), `date must be a date such as 2027-01-31`},
		"days with date":               {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    date = \"2027-03-01\"\n    days_of_week = [\"monday\"]\n    hour = 1"), `days_of_week applies to frequency weekly only`},
		"unknown date repeat":          {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    date = \"2027-03-01\"\n    date_repeat = \"weekly\"\n    hour = 1"), `date_repeat must be one of`},
		"hour 24":                      {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    date = \"2027-03-01\"\n    hour = 24"), `hour must be between 0 and 23`},
		"minute 60":                    {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    date = \"2027-03-01\"\n    hour = 1\n    minute = 60"), `minute must be between 0 and 59`},
		"until hour without a repeat":  {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    date = \"2027-03-01\"\n    hour = 1\n    repeat_until_hour = 5"), `repeat_until_hour applies with repeat_every_hours only`},
		"repeat without an until hour": {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    date = \"2027-03-01\"\n    hour = 1\n    repeat_every_hours = 2"), `Set repeat_until_hour together with repeat_every_hours`},
		"until hour before the hour":   {smartTestScheduled("tfacc-v", "    frequency = \"date\"\n    date = \"2027-03-01\"\n    hour = 9\n    repeat_every_hours = 2\n    repeat_until_hour = 4"), `repeat_until_hour must not be before hour 9`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      smartTestConfig(f, tc.body),
					PlanOnly:    true,
					ExpectError: wrapped(tc.want),
				}},
			})
		})
	}

	if n := f.Calls(smartTestSet); n != 0 {
		t.Errorf("a refused configuration sent %d writes", n)
	}
}

// Create never adopts: a name a test task already has is refused, and that
// task can be imported instead.
func TestStorageSmartTestTaskCreateRefusesTakenName(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	id := f.AddSmartTest("tfacc-taken", "quick")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      smartTestConfig(f, smartTestWeekly("tfacc-taken", "")),
				ExpectError: wrapped("Test task already exists"),
			},
			{
				// Imported, it is managed: DSM's weekly Sunday task is changed
				// to the configuration.
				Config:             smartTestConfig(f, smartTestWeekly("tfacc-taken", "")),
				ResourceName:       smartTestAddr,
				ImportState:        true,
				ImportStateId:      strconv.FormatInt(id, 10),
				ImportStatePersist: true,
			},
			{
				Config: smartTestConfig(f, smartTestWeekly("tfacc-taken", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(smartTestAddr, "id", strconv.FormatInt(id, 10)),
					smartTestIs(f, "tfacc-taken", map[string]any{"enabled": false}, map[string]any{"week_name": "1,5", "hour": 3}),
				),
			},
		},
	})

	if n := f.Calls(smartTestSet); n != 1 {
		t.Fatalf("set sent %d times, want 1: the refused create must send none", n)
	}
}

// A rename onto a name another test task has is refused before anything is
// sent: DSM would answer it as it answers a busy system.
func TestStorageSmartTestTaskRenameRefusesTakenName(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddSmartTest("tfacc-other", "quick")

	var sets int

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             smartTestGone(f, "tfacc-mine"),
		Steps: []resource.TestStep{
			{
				Config: smartTestConfig(f, smartTestWeekly("tfacc-mine", "")),
				Check:  func(*terraform.State) error { sets = f.Calls(smartTestSet); return nil },
			},
			{
				Config:      smartTestConfig(f, smartTestWeekly("tfacc-other", "")),
				ExpectError: wrapped("Test task name is taken"),
			},
			{
				// Nothing was sent, and nothing is pending: the old name is
				// still managed.
				PreConfig: func() {
					if n := f.Calls(smartTestSet); n != sets {
						t.Errorf("a refused rename sent %d writes", n-sets)
					}
				},
				Config: smartTestConfig(f, smartTestWeekly("tfacc-mine", "")),
				Check:  resource.TestCheckResourceAttr(smartTestAddr, "name", "tfacc-mine"),
			},
		},
	})

	if ids := f.SmartTestIDs("tfacc-other"); len(ids) != 1 {
		t.Fatalf("test tasks named tfacc-other: %v, want the one DSM had", ids)
	}
}

// A task the resource has no form for is refused on import, never guessed at.
func TestStorageSmartTestTaskImportRefusesUnmanaged(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change func(f *dsmfake.Fake, id int64)
		want   string
	}{
		"an IronWolf test": {func(f *dsmfake.Fake, id int64) { f.SetSmartTestApp(id, map[string]any{"test_type": "adv"}) }, `manages S.M.A.R.T. tests only`},
		"selected drives":  {func(f *dsmfake.Fake, id int64) { f.SetSmartTestApp(id, map[string]any{"test_range": "sel"}) }, `tests selected drives`},
		"a minute repeat":  {func(f *dsmfake.Fake, id int64) { f.SetSmartTestSchedule(id, map[string]any{"repeat_min": 5}) }, `it repeats every 5 minutes`},
		"an unknown repeat": {func(f *dsmfake.Fake, id int64) {
			f.SetSmartTestSchedule(id, map[string]any{"date_type": 1, "repeat": 4})
		}, `repeat 4 on a date`},
		"a missing task": {func(f *dsmfake.Fake, id int64) { f.RemoveSmartTest(id) }, `Cannot import non-existent remote object`},
		"not a number":   {nil, `Invalid import ID`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			id := strconv.FormatInt(f.AddSmartTest("tfacc-odd", "quick"), 10)

			if tc.change == nil {
				id = "tfacc-odd"
			} else {
				tc.change(f, 1)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:        smartTestConfig(f, smartTestWeekly("tfacc-odd", "")),
					ResourceName:  smartTestAddr,
					ImportState:   true,
					ImportStateId: id,
					ExpectError:   wrapped(tc.want),
				}},
			})

			if n := f.Calls(smartTestSet); n != 0 {
				t.Errorf("a refused import sent %d writes", n)
			}
		})
	}
}

// A create DSM refused saves nothing; one whose reply was lost although DSM
// acted is read back and saved as tainted, never sent again.
func TestStorageSmartTestTaskCreateOutcomes(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             smartTestGone(f, "tfacc-lost"),
		Steps: []resource.TestStep{
			{
				// 117 without a task: DSM refused, or was busy.
				PreConfig:   func() { f.FailOnce(smartTestSet, 117) },
				Config:      smartTestConfig(f, smartTestWeekly("tfacc-lost", "")),
				ExpectError: wrapped("DSM test task may have been created"),
				Check:       smartTestGone(f, "tfacc-lost"),
			},
			{
				PreConfig:   func() { f.FailAfterOnce(smartTestSet, 117) },
				Config:      smartTestConfig(f, smartTestWeekly("tfacc-lost", "")),
				ExpectError: wrapped("DSM test task created, but the reply was lost"),
			},
			{
				// Tainted: the next apply replaces it.
				Config:             smartTestConfig(f, smartTestWeekly("tfacc-lost", "")),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})

	if n := f.Calls(smartTestSet); n != 2 {
		t.Fatalf("set sent %d times, want 2", n)
	}
}

// A write DSM answered but did not apply is an error, and state keeps what
// DSM shows.
func TestStorageSmartTestTaskUnconfirmedWrite(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             smartTestGone(f, "tfacc-ign"),
		Steps: []resource.TestStep{
			{Config: smartTestConfig(f, smartTestWeekly("tfacc-ign", ""))},
			{
				PreConfig:   func() { f.IgnoreOnce(smartTestSet) },
				Config:      smartTestConfig(f, smartTestScheduled("tfacc-ign", "    frequency = \"weekly\"\n    days_of_week = [\"sunday\"]\n    hour = 1")),
				ExpectError: wrapped("DSM accepted the change, but did not show it"),
			},
			{
				Config:             smartTestConfig(f, smartTestScheduled("tfacc-ign", "    frequency = \"weekly\"\n    days_of_week = [\"sunday\"]\n    hour = 1")),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// What changed in DSM is planned back, a task deleted there is created again,
// and a task under the id with another name is never touched.
func TestStorageSmartTestTaskChangedInDSM(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := smartTestConfig(f, smartTestWeekly("tfacc-drift", ""))

	id := func() int64 {
		ids := f.SmartTestIDs("tfacc-drift")
		if len(ids) != 1 {
			t.Fatalf("test tasks named tfacc-drift: %v", ids)
		}

		return ids[0]
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Turned on and moved in DSM: the apply puts it back.
				PreConfig: func() {
					f.SetSmartTestEnabled(id(), true)
					f.SetSmartTestSchedule(id(), map[string]any{"week_name": "0", "hour": 9})
				},
				Config: config,
				Check: smartTestIs(f, "tfacc-drift", map[string]any{"enabled": false},
					map[string]any{"week_name": "1,5", "hour": 3}),
			},
			{
				// Deleted in DSM: created again.
				PreConfig: func() { f.RemoveSmartTest(id()) },
				Config:    config,
				Check:     smartTestIs(f, "tfacc-drift", map[string]any{"enabled": false}, nil),
			},
			{
				// Renamed in DSM: the id may be another task's by now.
				PreConfig:   func() { f.RenameSmartTest(id(), "tfacc-stranger") },
				Config:      config,
				ExpectError: wrapped("Test task was replaced outside Terraform"),
			},
			{
				// Renamed back, it is managed again.
				PreConfig: func() {
					ids := f.SmartTestIDs("tfacc-stranger")
					f.RenameSmartTest(ids[0], "tfacc-drift")
				},
				Config: config,
			},
			{
				// Changed to a test of selected drives: state cannot hold it.
				PreConfig:   func() { f.SetSmartTestApp(id(), map[string]any{"test_range": "sel"}) },
				Config:      config,
				ExpectError: wrapped("Test task is not one this resource manages"),
			},
			{
				PreConfig: func() { f.SetSmartTestApp(id(), map[string]any{"test_range": "all"}) },
				Config:    config,
			},
		},
	})

	if ids := f.SmartTestIDs("tfacc-drift"); len(ids) != 0 {
		t.Fatalf("test tasks left after destroy: %v", ids)
	}
}

// A write DSM answered as busy although it applied it is confirmed by the
// read-back: the rename is saved, without an error.
func TestStorageSmartTestTaskBusyWriteApplied(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             smartTestGone(f, "tfacc-new"),
		Steps: []resource.TestStep{
			{Config: smartTestConfig(f, smartTestWeekly("tfacc-old", ""))},
			{
				PreConfig: func() { f.FailAfterOnce(smartTestSet, 117) },
				Config:    smartTestConfig(f, smartTestWeekly("tfacc-new", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(smartTestAddr, "name", "tfacc-new"),
					smartTestGone(f, "tfacc-old"),
				),
			},
		},
	})
}

// A rename DSM acknowledged but showed only later is taken from DSM by the
// next read, and only by that one: a later rename in DSM is refused again.
func TestStorageSmartTestTaskRenameAppliedLate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	var id int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             smartTestGone(f, "tfacc-late"),
		Steps: []resource.TestStep{
			{
				Config: smartTestConfig(f, smartTestWeekly("tfacc-early", "")),
				Check:  func(*terraform.State) error { id = f.SmartTestIDs("tfacc-early")[0]; return nil },
			},
			{
				PreConfig:   func() { f.IgnoreOnce(smartTestSet) },
				Config:      smartTestConfig(f, smartTestWeekly("tfacc-late", "")),
				ExpectError: wrapped("did not show"),
			},
			{
				PreConfig: func() { f.RenameSmartTest(id, "tfacc-late") },
				Config:    smartTestConfig(f, smartTestWeekly("tfacc-late", "")),
				Check:     resource.TestCheckResourceAttr(smartTestAddr, "name", "tfacc-late"),
			},
			{
				// The binding was used up: a rename in DSM is refused again.
				PreConfig:   func() { f.RenameSmartTest(id, "tfacc-other") },
				Config:      smartTestConfig(f, smartTestWeekly("tfacc-late", "")),
				ExpectError: wrapped("replaced outside Terraform"),
			},
			{
				PreConfig: func() { f.RenameSmartTest(id, "tfacc-late") },
				Config:    smartTestConfig(f, smartTestWeekly("tfacc-late", "")),
			},
		},
	})
}

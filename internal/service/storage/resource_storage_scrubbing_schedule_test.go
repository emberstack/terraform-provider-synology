package storage_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const scrubRes = "synology_storage_scrubbing_schedule.test"

func scrubConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "resource \"synology_storage_scrubbing_schedule\" \"test\" {\n"+body+"}\n")
}

func scrubbing(f *dsmfake.Fake, check func(dsmfake.FakeScrubbing) error) resource.TestCheckFunc {
	return func(*terraform.State) error { return check(f.Scrubbing()) }
}

// plan builds a 168-hour plan with the given hours of the given days on.
func plan(days map[int][]int) string {
	b := []byte(strings.Repeat("0", 168))
	for d, hours := range days {
		for _, h := range hours {
			b[24*d+h] = '1'
		}
	}

	return string(b)
}

func TestStorageScrubbingScheduleLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddVolume("/volume2", "btrfs", "/dev/sdc1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves DSM as it is.
		CheckDestroy: scrubbing(f, func(s dsmfake.FakeScrubbing) error {
			if !s.Enabled {
				return fmt.Errorf("destroy changed DSM: %+v", s)
			}

			return nil
		}),
		Steps: []resource.TestStep{
			{
				// Turn the schedule on, every 3 months, limited to Sunday
				// and Saturday nights, on both spaces.
				Config: scrubConfig(f, `
  enabled         = true
  interval_months = 3
  start_time      = "2027-02-01T01:00:00+02:00"
  limit_run_time  = true
  run_window = {
    sunday   = [0, 1, 2]
    saturday = [23]
  }
  spaces = ["/dev/sdc1", "/dev/sdb1"]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scrubRes, "id", "scrubbing"),
					resource.TestCheckResourceAttr(scrubRes, "enabled", "true"),
					resource.TestCheckResourceAttr(scrubRes, "interval_months", "3"),
					resource.TestCheckResourceAttr(scrubRes, "start_time", "2027-02-01T01:00:00+02:00"),
					resource.TestCheckResourceAttr(scrubRes, "next_run", "2027-01-31T23:00:00Z"),
					resource.TestCheckResourceAttr(scrubRes, "limit_run_time", "true"),
					resource.TestCheckResourceAttr(scrubRes, "run_window.%", "2"),
					resource.TestCheckResourceAttr(scrubRes, "run_window.sunday.#", "3"),
					resource.TestCheckTypeSetElemAttr(scrubRes, "run_window.saturday.*", "23"),
					resource.TestCheckResourceAttr(scrubRes, "spaces.#", "2"),
					resource.TestCheckResourceAttr(scrubRes, "spaces.0", "/dev/sdc1"),
					resource.TestCheckResourceAttr(scrubRes, "available_spaces.#", "2"),
					resource.TestCheckResourceAttr(scrubRes, "available_spaces.0.space_path", "/dev/sdb1"),
					resource.TestCheckResourceAttr(scrubRes, "available_spaces.0.volumes.0", "/volume1"),
					scrubbing(f, func(s dsmfake.FakeScrubbing) error {
						if !s.Enabled || s.Interval != 2 || s.StartTime != 1801436400 || s.RunTimeOption != "run_setting_time" ||
							s.Plan != plan(map[int][]int{0: {0, 1, 2}, 6: {23}}) || !slices.Equal(s.Order, []string{"/dev/sdc1", "/dev/sdb1"}) {
							return fmt.Errorf("DSM holds %+v", s)
						}

						return nil
					}),
				),
			},
			{
				// A change in DSM to a setting the configuration leaves unset
				// shows in state and plans nothing... after the configuration
				// stops managing it.
				Config: scrubConfig(f, `
  enabled = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// The run window alone keeps the planned run: no new
				// schedule.
				PreConfig: func() { f.FailOnce("SYNO.Storage.CGI.Storage.set_data_scrubbing_schedule", 117) },
				Config: scrubConfig(f, `
  enabled    = true
  run_window = { monday = [3] }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scrubRes, "run_window.%", "1"),
					resource.TestCheckResourceAttr(scrubRes, "start_time", "2027-02-01T01:00:00+02:00"),
				),
			},
			{
				ResourceName:            scrubRes,
				ImportState:             true,
				ImportStateId:           "scrubbing",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"start_time"},
			},
			{
				ResourceName:    scrubRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  scrubRes,
				ImportState:   true,
				ImportStateId: "dedupe",
				ExpectError:   regexp.MustCompile(`only\s+import\s+ID\s+is\s+"scrubbing"`),
			},
		},
	})
}

func TestStorageScrubbingScheduleRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	// The parallel subtests run once this function returns; the check runs
	// after them.
	t.Cleanup(func() {
		if n := f.Calls("SYNO.Storage.CGI.Storage.set_schedule_plan") + f.Calls("SYNO.Storage.CGI.Storage.set_data_scrubbing_schedule"); n != 0 {
			t.Errorf("%d writes were sent", n)
		}
	})

	for name, tc := range map[string]struct{ body, want string }{
		"interval":      {"  interval_months = 2\n", `Invalid interval`},
		"start":         {"  start_time = \"tomorrow\"\n", `Invalid start time`},
		"day":           {"  run_window = { someday = [1] }\n", `Unknown day`},
		"hour":          {"  run_window = { monday = [24] }\n", `Hour out of range`},
		"empty day":     {"  run_window = { monday = [] }\n", `Day without hours`},
		"empty window":  {"  limit_run_time = true\n  run_window = {}\n", `Empty run window`},
		"twice":         {"  spaces = [\"/dev/sdb1\", \"/dev/sdb1\"]\n", `Space listed twice`},
		"unknown space": {"  spaces = [\"/dev/nope\"]\n", `cannot scrub space "/dev/nope"`},
		"no interval":   {"  enabled = true\n  start_time = \"2027-02-01T00:00:00Z\"\n", `set interval_months`},
		"no start":      {"  enabled = true\n  interval_months = 1\n", `set start_time`},
		"off, window":   {"  limit_run_time = true\n  run_window = { friday = [22] }\n", `(?s)only.+while.+scheduled.+scrubbing.+is.+on`},
		"off, interval": {"  enabled = false\n  interval_months = 1\n", `(?s)keeps.+interval_months.+only`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: scrubConfig(f, tc.body), ExpectError: regexp.MustCompile(tc.want)}},
			})
		})
	}
}

func TestStorageScrubbingScheduleWithoutChange(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			// DSM's defaults: nothing to write; never-set values read null.
			Config: scrubConfig(f, "  enabled = false\n  limit_run_time = false\n  spaces = [\"/dev/sdb1\"]\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr(scrubRes, "interval_months"),
				resource.TestCheckNoResourceAttr(scrubRes, "start_time"),
				resource.TestCheckNoResourceAttr(scrubRes, "next_run"),
				resource.TestCheckResourceAttr(scrubRes, "run_window.%", "7"),
				resource.TestCheckResourceAttr(scrubRes, "run_window.monday.#", "24"),
			),
		}},
	})

	if n := f.Calls("SYNO.Storage.CGI.Storage.set_schedule_plan"); n != 0 {
		t.Errorf("%d writes were sent", n)
	}
}

func TestStorageScrubbingScheduleWriteIgnored(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IgnoreOnce("SYNO.Storage.CGI.Storage.set_schedule_plan")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: scrubConfig(f, "  enabled = true\n  interval_months = 1\n  start_time = \"2027-02-01T00:00:00Z\"\n"+
				"  limit_run_time = true\n  run_window = { friday = [22, 23] }\n"),
			ExpectError: regexp.MustCompile(`(?s)DSM.+accepted.+the.+change,.+but.+did.+not.+show.+it`),
		}},
	})
}

func TestStorageScrubbingScheduleSpacesOff(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: scrubConfig(f, "  spaces = []\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(scrubRes, "spaces.#", "0"),
				scrubbing(f, func(s dsmfake.FakeScrubbing) error {
					if len(s.Order) != 0 {
						return fmt.Errorf("DSM still schedules %v", s.Order)
					}

					return nil
				}),
			),
		}},
	})
}

const dedupeRes = "synology_storage_dedupe_schedule.test"

func TestStorageDedupeSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(body string) string {
		return acctest.FakeConfig(f, "resource \"synology_storage_dedupe_schedule\" \"test\" {\n"+body+"}\n")
	}

	want := plan(map[int][]int{0: {1, 2}, 3: {4}})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if got := f.DedupePlan(); got != want {
				return fmt.Errorf("destroy changed DSM's plan")
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				// Unset: DSM's default shows, nothing is written.
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(dedupeRes, "id", "dedupe"),
					resource.TestCheckResourceAttr(dedupeRes, "run_window.%", "7"),
					resource.TestCheckResourceAttr(dedupeRes, "run_window.sunday.#", "24"),
					resource.TestCheckResourceAttr(dedupeRes, "run_window.monday.#", "11"),
					resource.TestCheckTypeSetElemAttr(dedupeRes, "run_window.monday.*", "6"),
					resource.TestCheckTypeSetElemAttr(dedupeRes, "run_window.monday.*", "20"),
				),
			},
			{
				Config: config("  run_window = {\n    sunday    = [2, 1]\n    wednesday = [4]\n  }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(dedupeRes, "run_window.%", "2"),
					func(*terraform.State) error {
						if got := f.DedupePlan(); got != want {
							return fmt.Errorf("DSM holds %s", got)
						}

						return nil
					},
				),
			},
			{
				// A change made in DSM shows as a diff.
				PreConfig: func() { f.SetDedupePlan(strings.Repeat("1", 168)) },
				Config:    config("  run_window = {\n    sunday    = [2, 1]\n    wednesday = [4]\n  }\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dedupeRes, plancheck.ResourceActionUpdate)},
				},
			},
			{
				ResourceName:      dedupeRes,
				ImportState:       true,
				ImportStateId:     "dedupe",
				ImportStateVerify: true,
			},
			{
				ResourceName:    dedupeRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})

	if n := f.Calls("SYNO.Storage.CGI.BtrfsDedupe.set_schedule_plan"); n != 2 {
		t.Errorf("%d writes, want 2", n)
	}
}

func TestStorageDedupeScheduleInvalid(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PlanOnly:    true,
			Config:      acctest.FakeConfig(f, "resource \"synology_storage_dedupe_schedule\" \"test\" {\n  run_window = { Sunday = [1] }\n}\n"),
			ExpectError: regexp.MustCompile(`Unknown day`),
		}},
	})
}

// Turning the schedule off: DSM clears the interval, start time and run-time
// limit, and the plan says they are unknown until it reads them.
func TestStorageScrubbingScheduleOff(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: scrubConfig(f, "  enabled = true\n  interval_months = 12\n  start_time = \"2027-02-01T00:00:00Z\"\n"+
					"  limit_run_time = true\n  run_window = { friday = [22, 23] }\n"),
				Check: resource.TestCheckResourceAttr(scrubRes, "next_run", "2027-02-01T00:00:00Z"),
			},
			{
				Config: scrubConfig(f, "  enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scrubRes, "enabled", "false"),
					resource.TestCheckNoResourceAttr(scrubRes, "interval_months"),
					resource.TestCheckNoResourceAttr(scrubRes, "start_time"),
					resource.TestCheckNoResourceAttr(scrubRes, "next_run"),
					resource.TestCheckResourceAttr(scrubRes, "limit_run_time", "false"),
					// DSM keeps the hours.
					resource.TestCheckResourceAttr(scrubRes, "run_window.friday.#", "2"),
					scrubbing(f, func(s dsmfake.FakeScrubbing) error {
						if s.Enabled || s.Interval != 0 || s.StartTime != 0 || s.RunTimeOption != "run_all_time" {
							return fmt.Errorf("DSM holds %+v", s)
						}

						return nil
					}),
				),
			},
		},
	})
}

const reclaimRes = "synology_storage_space_reclamation_schedule.test"

func TestStorageSpaceReclamationSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(body string) string {
		return acctest.FakeConfig(f, "resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n"+body+"}\n")
	}

	want := plan(map[int][]int{6: {1, 2}})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if p, o := f.Reclaim(); p != want || o != "run_setting_time" {
				return fmt.Errorf("destroy changed DSM's schedule")
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				// Unset: DSM's default, any time, shows; nothing is written.
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(reclaimRes, "id", "space-reclamation"),
					resource.TestCheckResourceAttr(reclaimRes, "limit_run_time", "false"),
					resource.TestCheckResourceAttr(reclaimRes, "run_window.%", "7"),
				),
			},
			{
				Config: config("  limit_run_time = true\n  run_window = { saturday = [1, 2] }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(reclaimRes, "limit_run_time", "true"),
					resource.TestCheckResourceAttr(reclaimRes, "run_window.%", "1"),
					func(*terraform.State) error {
						if p, o := f.Reclaim(); p != want || o != "run_setting_time" {
							return fmt.Errorf("DSM holds %s, %s", p, o)
						}

						return nil
					},
				),
			},
			{
				// A change made in DSM to a managed setting shows
				// as a diff and is put back.
				PreConfig: func() { f.SetReclaim(want, "run_all_time") },
				Config:    config("  limit_run_time = true\n  run_window = { saturday = [1, 2] }\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(reclaimRes, plancheck.ResourceActionUpdate)},
				},
			},
			{
				ResourceName:      reclaimRes,
				ImportState:       true,
				ImportStateId:     "space-reclamation",
				ImportStateVerify: true,
			},
			{
				ResourceName:    reclaimRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})

	if n := f.Calls("SYNO.Storage.CGI.Storage.set_space_reclaim_schedule"); n != 2 {
		t.Errorf("%d writes, want 2", n)
	}
}

func TestStorageSpaceReclamationScheduleRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IgnoreOnce("SYNO.Storage.CGI.Storage.set_space_reclaim_schedule")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PlanOnly:    true,
				Config:      acctest.FakeConfig(f, "resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n  limit_run_time = true\n  run_window = {}\n}\n"),
				ExpectError: regexp.MustCompile(`Empty run window`),
			},
			{
				Config:      acctest.FakeConfig(f, "resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n  limit_run_time = true\n}\n"),
				ExpectError: regexp.MustCompile(`(?s)DSM.+accepted.+the.+change,.+but.+did.+not.+show.+it`),
			},
		},
	})
}

// changeAfterPlan changes DSM once the plan is made, as a change in DSM
// between a saved plan and its apply would.
type changeAfterPlan func()

func (c changeAfterPlan) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	c()
}

// DSM's run order still names a space it can no longer scrub on a schedule (a
// pool that went degraded, or was removed). The configuration leaves spaces
// unset, so they are not managed: a change of the interval goes through.
func TestStorageScrubbingScheduleUnmanagedStaleSpace(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetScrubbing(dsmfake.FakeScrubbing{
		Enabled: true, Interval: 1, StartTime: 1801436400, RunTimeOption: "run_all_time",
		Plan: strings.Repeat("1", 168), Order: []string{"/dev/sdb1", "/dev/sdz1"},
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: scrubConfig(f, "  enabled = true\n  interval_months = 3\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(scrubRes, "interval_months", "3"),
				func(*terraform.State) error {
					if n := f.Calls("SYNO.Storage.CGI.Storage.set_data_scrubbing_schedule"); n != 0 {
						return fmt.Errorf("%d space writes; unmanaged spaces are left as DSM has them", n)
					}

					return nil
				},
			),
		}},
	})
}

// A configuration that writes start_time with an offset imports without a
// planned change: DSM keeps epoch seconds, and import reads them in UTC.
func TestStorageScrubbingScheduleImportWithOffsetStartTime(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	body := "  enabled = true\n  interval_months = 3\n  start_time = \"2027-02-01T01:00:00+02:00\"\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: scrubConfig(f, body)},
			{
				Config:          scrubConfig(f, body),
				ResourceName:    scrubRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// A start time in another offset that names the instant DSM has plans
// nothing; a real change still writes, and keeps the planned text.
func TestStorageScrubbingScheduleStartTimeOffset(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: scrubConfig(f, "  enabled = true\n  interval_months = 3\n  start_time = \"2027-02-01T01:00:00+02:00\"\n")},
			{
				Config: scrubConfig(f, "  enabled = true\n  interval_months = 3\n  start_time = \"2027-01-31T23:00:00Z\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: scrubConfig(f, "  enabled = true\n  interval_months = 6\n  start_time = \"2027-01-31T23:00:00Z\"\n"),
				Check:  resource.TestCheckResourceAttr(scrubRes, "interval_months", "6"),
			},
		},
	})
}

// Storage Manager restarts the schedule only when it stays on: turning it off
// sends set_new_schedule false.
func TestStorageScrubbingScheduleOffKeepsSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	newSchedule := func(want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got, sent := f.LastNewSchedule(); !sent || got != want {
				return fmt.Errorf("the last plan write sent set_new_schedule %t (sent %t), want %t", got, sent, want)
			}

			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: scrubConfig(f, "  enabled = true\n  interval_months = 3\n  start_time = \"2027-02-01T00:00:00Z\"\n"),
				Check:  newSchedule(true),
			},
			{
				Config: scrubConfig(f, "  enabled = false\n"),
				Check:  newSchedule(false),
			},
		},
	})
}

// On a DSM with storage pools, Storage Manager offers the pools it can
// schedule, never the volumes on them.
func TestStorageScrubbingSchedulePools(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddScrubbingPool("/dev/vg1", true)
	f.AddScrubbingPool("/dev/vg2", false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      scrubConfig(f, "  spaces = [\"/dev/sdb1\"]\n"),
				ExpectError: regexp.MustCompile(`cannot scrub space "/dev/sdb1"`),
			},
			{
				Config: scrubConfig(f, "  spaces = [\"/dev/vg1\"]\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scrubRes, "available_spaces.#", "1"),
					resource.TestCheckResourceAttr(scrubRes, "available_spaces.0.space_path", "/dev/vg1"),
					resource.TestCheckResourceAttr(scrubRes, "spaces.0", "/dev/vg1"),
				),
			},
		},
	})
}

// The configuration manages the interval only; DSM's run window changes
// between the plan and the apply. The unset settings are planned as unknown
// when a write is due, so the apply's read-back is not rejected.
func TestStorageScrubbingScheduleUnmanagedChangeDuringApply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	body := func(months int) string {
		return scrubConfig(f, fmt.Sprintf("  enabled = true\n  interval_months = %d\n  start_time = \"2027-02-01T00:00:00Z\"\n", months))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: body(3)},
			{
				Config: body(6),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(scrubRes, tfjsonpath.New("run_window")),
						changeAfterPlan(func() {
							sc := f.Scrubbing()
							sc.Plan = plan(map[int][]int{0: {1, 2}})
							sc.RunTimeOption = "run_setting_time"
							f.SetScrubbing(sc)
						}),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scrubRes, "interval_months", "6"),
					resource.TestCheckResourceAttr(scrubRes, "limit_run_time", "true"),
				),
			},
		},
	})
}

// The same for space reclamation: a change DSM shows between the plan and the
// apply of another setting is read back, not rejected.
func TestStorageSpaceReclamationUnmanagedChangeDuringApply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	cfg := func(limit bool) string {
		return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n  limit_run_time = %t\n}\n", limit))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: cfg(false)},
			{
				Config: cfg(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{changeAfterPlan(func() { f.SetReclaim(plan(map[int][]int{6: {3}}), "run_all_time") })},
				},
				Check: resource.TestCheckResourceAttr("synology_storage_space_reclamation_schedule.test", "run_window.%", "1"),
			},
			{
				Config: cfg(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// Configured spaces are authoritative: an order changed in DSM after the
// plan stops the apply.
func TestStorageScrubbingScheduleSpacesChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddVolume("/volume2", "btrfs", "/dev/sdc1")

	body := func(months int) string {
		return scrubConfig(f, fmt.Sprintf("  enabled = true\n  interval_months = %d\n  start_time = \"2027-02-01T00:00:00Z\"\n  spaces = [\"/dev/sdb1\"]\n", months))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: body(3)},
			{
				Config: body(6),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{changeAfterPlan(func() {
						sc := f.Scrubbing()
						sc.Order = []string{"/dev/sdc1", "/dev/sdb1"}
						f.SetScrubbing(sc)
					})},
				},
				ExpectError: regexp.MustCompile(`Scrubbing spaces changed after the plan`),
			},
		},
	})

	if got := f.Scrubbing(); got.Interval != 2 || !slices.Equal(got.Order, []string{"/dev/sdc1", "/dev/sdb1"}) {
		t.Errorf("DSM's schedule is %+v; the stale apply must write nothing", got)
	}
}

// The scrubbing and space reclamation schedules live in one Storage Manager
// configuration, so their writes never overlap: both hold one lock from the
// read before a write to the read that confirms it. The fake holds each
// write a while and fails the test on any Storage Manager call that arrives
// meanwhile.
func TestStorageScheduleWritesSerialised(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.CheckSerialStorageWrites()

	config := func(hour int) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_storage_scrubbing_schedule" "test" {
  enabled         = true
  interval_months = 3
  start_time      = "2027-02-01T01:00:00Z"
  limit_run_time  = true
  run_window      = { sunday = [%[1]d] }
}

resource "synology_storage_space_reclamation_schedule" "test" {
  limit_run_time = true
  run_window     = { saturday = [%[1]d] }
}
`, hour))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(1)},
			{
				Config: config(2),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(scrubRes, "run_window.sunday.0", "2"),
					resource.TestCheckResourceAttr(reclaimRes, "run_window.saturday.0", "2"),
				),
			},
		},
	})
}

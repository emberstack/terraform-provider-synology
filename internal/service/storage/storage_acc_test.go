package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccStorageDataSources reads the storage data sources. It changes
// nothing, so it needs only TF_ACC and the connection variables.
func TestAccStorageDataSources(t *testing.T) {
	acctest.PreCheck(t)

	c := acctest.Client(t)
	volume := acctest.ShareVolume(t, c)

	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(fmt.Sprintf(`
data "synology_storage_volumes" "all" {}
data "synology_storage_pools" "all" {}
data "synology_storage_disks" "all" {}

data "synology_storage_volume" "test" {
  path = %q
}
`, volume)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_storage_volumes.all", "volumes.0.path"),
				resource.TestCheckResourceAttrSet("data.synology_storage_pools.all", "pools.#"),
				resource.TestCheckResourceAttrSet("data.synology_storage_disks.all", "disks.#"),
				resource.TestCheckResourceAttr("data.synology_storage_volume.test", "path", volume),
				resource.TestCheckResourceAttrSet("data.synology_storage_volume.test", "fs_type"),
				resource.TestCheckResourceAttrWith("data.synology_storage_volume.test", "size_bytes", positive),
				resource.TestCheckResourceAttrWith("data.synology_storage_volume.test", "free_bytes", positive),
			),
		}},
	})
}

func positive(v string) error {
	var n int64
	if _, err := fmt.Sscan(v, &n); err != nil || n <= 0 {
		return fmt.Errorf("%q is not a positive number", v)
	}

	return nil
}

// awayFrom returns two hours of the day at least six hours from now, in UTC,
// and the day after tomorrow's name, so a run window never covers the
// current hour.
func awayFrom(now time.Time) (string, int, int) {
	h := (now.UTC().Hour() + 8) % 24

	return dsmstorage.Days[int(now.UTC().Add(48*time.Hour).Weekday())], h, (h + 1) % 24
}

// TestAccStorageScrubbingSchedule turns scheduled scrubbing on, starting
// next year in hours away from now, changes it, imports it, and restores
// DSM's schedule afterwards.
func TestAccStorageScrubbingSchedule(t *testing.T) {
	acctest.PreCheckSettings(t)

	c := acctest.Client(t)
	acctest.ScrubbingSnapshot(t, c)
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	spaces, err := dsmstorage.ScrubbingSpaces(context.Background(), c)
	if err != nil || len(spaces) == 0 {
		t.Fatalf("reading the spaces DSM can scrub: %v, %v", spaces, err)
	}

	space := spaces[0].Path
	start := time.Date(time.Now().Year()+1, time.February, 7, 1, 0, 0, 0, time.UTC).Format(time.RFC3339)
	day, h1, h2 := awayFrom(time.Now())

	config := func(interval int, window string) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_storage_scrubbing_schedule" "test" {
  enabled         = true
  interval_months = %d
  start_time      = %q
  limit_run_time  = true
  run_window      = %s
  spaces          = [%q]
}
`, interval, start, window, space))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			// Destroy leaves DSM's schedule as it is.
			s, err := dsmstorage.GetScrubbing(context.Background(), c)
			if err != nil || !s.Enabled {
				return fmt.Errorf("after destroy, DSM's schedule = %+v, %v; want it kept", s, err)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(3, fmt.Sprintf("{ %s = [%d, %d] }", day, h1, h2)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "enabled", "true"),
					resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "interval_months", "3"),
					resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "start_time", start),
					resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "run_window.%", "1"),
					resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "spaces.0", space),
					resource.TestCheckResourceAttrSet("synology_storage_scrubbing_schedule.test", "available_spaces.0.space_path"),
				),
			},
			{
				Config: config(6, fmt.Sprintf("{ %s = [%d] }", day, h1)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "interval_months", "6"),
					resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "run_window.%", "1"),
				),
			},
			{
				ResourceName:            "synology_storage_scrubbing_schedule.test",
				ImportState:             true,
				ImportStateId:           "scrubbing",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"next_run"},
			},
			{
				ResourceName:    "synology_storage_scrubbing_schedule.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Unset settings are not managed: nothing changes.
				Config: acctest.LiveConfig("resource \"synology_storage_scrubbing_schedule\" \"test\" {}\n"),
				Check:  resource.TestCheckResourceAttr("synology_storage_scrubbing_schedule.test", "interval_months", "6"),
			},
		},
	})
}

// TestAccStorageDedupeSchedule changes the deduplication hours, imports
// them, and restores DSM's hours afterwards.
func TestAccStorageDedupeSchedule(t *testing.T) {
	acctest.PreCheckSettings(t)

	c := acctest.Client(t)
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmstorage.Week, error) { return dsmstorage.GetDedupe(ctx, c) },
		func(ctx context.Context, w dsmstorage.Week) error { return dsmstorage.SetDedupe(ctx, c, w) })
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	day, h1, h2 := awayFrom(time.Now())

	config := func(window string) string {
		return acctest.LiveConfig("resource \"synology_storage_dedupe_schedule\" \"test\" {\n  run_window = " + window + "\n}\n")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf("{ %s = [%d, %d] }", day, h1, h2)),
				Check:  resource.TestCheckResourceAttr("synology_storage_dedupe_schedule.test", "run_window.%", "1"),
			},
			{
				Config: config(fmt.Sprintf("{ %s = [%d] }", day, h2)),
				Check:  resource.TestCheckResourceAttr("synology_storage_dedupe_schedule.test", fmt.Sprintf("run_window.%s.#", day), "1"),
			},
			{
				ResourceName:      "synology_storage_dedupe_schedule.test",
				ImportState:       true,
				ImportStateId:     "dedupe",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_storage_dedupe_schedule.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// TestAccStorageSpaceReclamationSchedule limits space reclamation to hours
// away from now, changes them, imports the schedule, and restores DSM's
// schedule afterwards.
func TestAccStorageSpaceReclamationSchedule(t *testing.T) {
	acctest.PreCheckSettings(t)

	c := acctest.Client(t)
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmstorage.Reclaim, error) { return dsmstorage.GetReclaim(ctx, c) },
		func(ctx context.Context, r dsmstorage.Reclaim) error { return dsmstorage.SetReclaim(ctx, c, r) })
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	day, h1, h2 := awayFrom(time.Now())

	config := func(window string) string {
		return acctest.LiveConfig("resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n  limit_run_time = true\n  run_window = " +
			window + "\n}\n")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf("{ %s = [%d, %d] }", day, h1, h2)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_storage_space_reclamation_schedule.test", "limit_run_time", "true"),
					resource.TestCheckResourceAttr("synology_storage_space_reclamation_schedule.test", "run_window.%", "1"),
				),
			},
			{
				Config: config(fmt.Sprintf("{ %s = [%d] }", day, h2)),
				Check:  resource.TestCheckResourceAttr("synology_storage_space_reclamation_schedule.test", fmt.Sprintf("run_window.%s.#", day), "1"),
			},
			{
				ResourceName:      "synology_storage_space_reclamation_schedule.test",
				ImportState:       true,
				ImportStateId:     "space-reclamation",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_storage_space_reclamation_schedule.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// TestAccStorageSmartTestTask creates, imports, changes and deletes one tfacc-
// test task through Terraform. The task is off whenever its schedule could be
// due, and on only while it is set for a date far ahead.
func TestAccStorageSmartTestTask(t *testing.T) {
	c, token := acctest.Setup(t, acctest.SmartTestTasks)
	name, renamed := acctest.Prefix+token+"-a", acctest.Prefix+token+"-a2"

	const addr = "synology_storage_smart_test_task.test"

	config := func(body string) string {
		return acctest.LiveConfig("\nresource \"synology_storage_smart_test_task\" \"test\" {\n" + body + "\n}\n")
	}

	far := `  schedule = {
    frequency = "date"
    date      = "2028-06-15"
    hour      = 3
    minute    = 30
  }`

	var id int64

	live := func(n string, check func(dsmstorage.SmartTest) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			tasks, err := dsmstorage.SmartTestsNamed(context.Background(), c, n)
			if err != nil || len(tasks) != 1 {
				return fmt.Errorf("test tasks named %s: %d, %v", n, len(tasks), err)
			}

			if id == 0 {
				id = tasks[0].ID
			}

			if tasks[0].ID != id {
				return fmt.Errorf("the task named %s has id %d, not %d: it was replaced, not changed in place", n, tasks[0].ID, id)
			}

			got, err := dsmstorage.GetSmartTest(context.Background(), c, id)
			if err != nil {
				return err
			}

			return check(got)
		}
	}

	is := func(enabled bool, style string, schedule dsmstorage.SmartTestSchedule) func(dsmstorage.SmartTest) error {
		return func(got dsmstorage.SmartTest) error {
			if got.Enabled != enabled || got.Style != style || got.TestType != dsmstorage.SmartTestTypeSmart ||
				got.Range != dsmstorage.SmartTestRangeAll || got.Schedule == nil || !got.Schedule.Equal(schedule) {
				return fmt.Errorf("DSM's task = %+v with schedule %+v (%v)", got, got.Schedule, got.ScheduleErr)
			}

			return nil
		}
	}

	onDate := dsmstorage.SmartTestSchedule{Frequency: "date", Date: "2028-06-15", DateRepeat: "none", Hour: 3, Minute: 30}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy:             acctest.CheckGone(c, acctest.SmartTestTasks, name, renamed),
		Steps: []resource.TestStep{
			{
				Config: config("  name    = \"" + name + "\"\n  enabled = false\n  type    = \"quick\"\n" + far),
				Check: resource.ComposeAggregateTestCheckFunc(
					live(name, is(false, dsmstorage.SmartTestStyleQuick, onDate)),
					resource.TestCheckResourceAttr(addr, "schedule.date_repeat", "none"),
					resource.TestCheckNoResourceAttr(addr, "schedule.days_of_week"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateIdFunc: func(*terraform.State) (string, error) { return fmt.Sprint(id), nil },
				ImportStateVerify: true,
			},
			{
				ResourceName:    addr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// On, while the date is far ahead.
				Config: config("  name = \"" + name + "\"\n  type = \"quick\"\n" + far),
				Check:  live(name, is(true, dsmstorage.SmartTestStyleQuick, onDate)),
			},
			{
				// Renamed in place, off, extended, weekly with an hourly repeat.
				Config: config("  name    = \"" + renamed + "\"\n  enabled = false\n  type    = \"extended\"\n" + `  schedule = {
    frequency          = "weekly"
    days_of_week       = ["monday", "friday"]
    hour               = 1
    repeat_every_hours = 2
    repeat_until_hour  = 21
  }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					live(renamed, is(false, dsmstorage.SmartTestStyleExtended, dsmstorage.SmartTestSchedule{
						Frequency: "weekly", DaysOfWeek: []string{"monday", "friday"}, DateRepeat: "none", Hour: 1, RepeatHours: 2, RepeatUntilHour: 21,
					})),
					resource.TestCheckResourceAttr(addr, "schedule.repeat_until_hour", "21"),
					resource.TestCheckNoResourceAttr(addr, "schedule.date"),
				),
			},
			{
				Config: config("  name    = \"" + renamed + "\"\n  enabled = false\n  type    = \"extended\"\n" + `  schedule = {
    frequency   = "date"
    date        = "2028-06-15"
    date_repeat = "every_6_months"
    hour        = 5
  }`),
				Check: live(renamed, is(false, dsmstorage.SmartTestStyleExtended,
					dsmstorage.SmartTestSchedule{Frequency: "date", Date: "2028-06-15", DateRepeat: "every_6_months", Hour: 5})),
			},
		},
	})
}

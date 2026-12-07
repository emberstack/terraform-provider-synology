package storage_test

import (
	"context"
	"errors"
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

// scrubbingSnapshot is the writable part of the scrubbing schedule.
type scrubbingSnapshot struct {
	Plan  dsmstorage.ScrubbingPlan
	Order []string
}

func readScrubbing(c *client.Client) func(context.Context) (scrubbingSnapshot, error) {
	return func(ctx context.Context) (scrubbingSnapshot, error) {
		s, err := dsmstorage.GetScrubbing(ctx, c)

		return scrubbingSnapshot{
			Plan:  dsmstorage.ScrubbingPlan{StartTime: s.StartTime, Plan: s.Plan, Interval: s.Interval, Enabled: s.Enabled, RunTimeOption: s.RunTimeOption},
			Order: s.Order,
		}, err
	}
}

func restoreScrubbing(c *client.Client) func(context.Context, scrubbingSnapshot) error {
	return func(ctx context.Context, s scrubbingSnapshot) error {
		spaces, err := dsmstorage.ScrubbingSpaces(ctx, c)
		if err != nil {
			return err
		}

		return errors.Join(dsmstorage.SetScrubbingSpaces(ctx, c, spaces, s.Order), dsmstorage.RestoreScrubbing(ctx, c, s.Plan))
	}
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
	acctest.SettingsSnapshot(t, readScrubbing(c), restoreScrubbing(c))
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

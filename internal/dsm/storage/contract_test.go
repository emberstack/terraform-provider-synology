package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the storage APIs answer the calls the provider makes. The
// volume, pool and disk lists and the schedules are read; with writes, each
// schedule is written back as DSM has it, which changes nothing.
func contract(t *testing.T, c *client.Client, volume string, writes bool) {
	t.Helper()

	ctx := context.Background()

	v, found, err := storage.FindVolume(ctx, c, volume)
	if err != nil || !found {
		t.Fatalf("find volume %s = %v, %v", volume, found, err)
	}

	if v.SizeBytes == nil || *v.SizeBytes <= 0 || v.FreeBytes == nil || *v.FreeBytes <= 0 || v.FSType == nil || v.Status == nil || v.ID == nil {
		t.Errorf("volume = %+v; want sizes, file system, status and id", v)
	}

	if _, err := storage.Pools(ctx, c); err != nil {
		t.Errorf("pools: %v", err)
	}

	if _, err := storage.Disks(ctx, c); err != nil {
		t.Errorf("disks: %v", err)
	}

	spaces, err := storage.ScrubbingSpaces(ctx, c)
	if err != nil {
		t.Fatalf("scrubbing spaces: %v", err)
	}

	onVolume := false

	for _, s := range spaces {
		for _, vol := range s.Volumes {
			onVolume = onVolume || vol == volume
		}
	}

	if !onVolume {
		t.Errorf("scrubbing spaces %+v; want one holding %s", spaces, volume)
	}

	scrubbing, err := storage.GetScrubbing(ctx, c)
	if err != nil {
		t.Fatalf("scrubbing schedule: %v", err)
	}

	dedupe, err := storage.GetDedupe(ctx, c)
	if err != nil {
		t.Fatalf("dedupe schedule: %v", err)
	}

	reclaim, err := storage.GetReclaim(ctx, c)
	if err != nil {
		t.Fatalf("space reclamation schedule: %v", err)
	}

	if !writes {
		return
	}

	err = storage.SetScrubbingPlan(ctx, c, storage.ScrubbingPlan{
		StartTime: scrubbing.StartTime, Plan: scrubbing.Plan, Interval: scrubbing.Interval, Enabled: scrubbing.Enabled,
		RunTimeOption: scrubbing.RunTimeOption,
	})
	if err != nil {
		t.Errorf("write the scrubbing plan back: %v", err)
	}

	if err := storage.SetScrubbingSpaces(ctx, c, spaces, scrubbing.Order); err != nil {
		t.Errorf("write the scrubbing spaces back: %v", err)
	}

	if err := storage.SetDedupe(ctx, c, dedupe); err != nil {
		t.Errorf("write the dedupe plan back: %v", err)
	}

	if err := storage.SetReclaim(ctx, c, reclaim); err != nil {
		t.Errorf("write the space reclamation schedule back: %v", err)
	}

	if after, err := storage.GetReclaim(ctx, c); err != nil || after != reclaim {
		t.Errorf("space reclamation schedule after writing it back = %+v, %v; was %+v", after, err, reclaim)
	}

	if after, err := storage.GetScrubbing(ctx, c); err != nil || after.Plan != scrubbing.Plan || after.Interval != scrubbing.Interval ||
		after.StartTime != scrubbing.StartTime || after.Enabled != scrubbing.Enabled || after.RunTimeOption != scrubbing.RunTimeOption {
		t.Errorf("scrubbing schedule after writing it back = %+v, %v; was %+v", after, err, scrubbing)
	}

	if after, err := storage.GetDedupe(ctx, c); err != nil || after != dedupe {
		t.Errorf("dedupe plan after writing it back differs: %v", err)
	}
}

func TestStorageContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "/volume1", true)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Storage.", "SYNO.Storage.CGI.")
}

// TestAccStorageContract reads only, so it needs no write opt-in.
func TestAccStorageContract(t *testing.T) {
	acctest.PreCheck(t)

	c := acctest.Client(t)
	contract(t, c, acctest.ShareVolume(t, c), false)
}

// TestAccStorageScheduleContract writes each schedule back as DSM has it, so
// it is a settings test.
func TestAccStorageScheduleContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c := acctest.Client(t)
	acctest.SettingsSnapshot(t, readSchedules(c), restoreSchedules(c))
	contract(t, c, acctest.ShareVolume(t, c), true)
}

// schedules are the writable parts of both schedules.
type schedules struct {
	Scrubbing storage.ScrubbingPlan
	Order     []string
	Dedupe    storage.Week
	Reclaim   storage.Reclaim
}

func readSchedules(c *client.Client) func(context.Context) (schedules, error) {
	return func(ctx context.Context) (schedules, error) {
		s, err := storage.GetScrubbing(ctx, c)
		if err != nil {
			return schedules{}, err
		}

		d, err := storage.GetDedupe(ctx, c)
		if err != nil {
			return schedules{}, err
		}

		r, err := storage.GetReclaim(ctx, c)

		return schedules{
			Reclaim:   r,
			Scrubbing: storage.ScrubbingPlan{StartTime: s.StartTime, Plan: s.Plan, Interval: s.Interval, Enabled: s.Enabled, RunTimeOption: s.RunTimeOption},
			Order:     s.Order,
			Dedupe:    d,
		}, err
	}
}

func restoreSchedules(c *client.Client) func(context.Context, schedules) error {
	return func(ctx context.Context, s schedules) error {
		spaces, err := storage.ScrubbingSpaces(ctx, c)
		if err != nil {
			return err
		}

		return errors.Join(
			storage.SetScrubbingSpaces(ctx, c, spaces, s.Order),
			storage.RestoreScrubbing(ctx, c, s.Scrubbing),
			storage.SetDedupe(ctx, c, s.Dedupe),
			storage.SetReclaim(ctx, c, s.Reclaim),
		)
	}
}

func TestWeek(t *testing.T) {
	t.Parallel()

	// DSM's default dedupe plan: weekends whole, weekday nights only.
	const plan = "111111111111111111111111111111100000000000001111111111100000000000001111111111100000000000001111111111100000000000001111111111100000000000001111111111111111111111111111"

	w, err := storage.ParseWeek(storage.MethodDedupeGet, plan)
	if err != nil {
		t.Fatal(err)
	}

	if w.String() != plan {
		t.Fatalf("String = %s", w.String())
	}

	for _, tc := range []struct {
		day, hour int
		on        bool
	}{{0, 12, true}, {1, 6, true}, {1, 7, false}, {1, 19, false}, {1, 20, true}, {5, 12, false}, {6, 12, true}} {
		if w[tc.day][tc.hour] != tc.on {
			t.Errorf("%s %d:00 = %v, want %v", storage.Days[tc.day], tc.hour, w[tc.day][tc.hour], tc.on)
		}
	}

	for _, bad := range []string{"", plan[:167], plan[:167] + "2"} {
		if _, err := storage.ParseWeek(storage.MethodDedupeGet, bad); err == nil {
			t.Errorf("ParseWeek(%q) accepted it", bad)
		}
	}

	if !(storage.Week{}).Empty() || storage.Full().Empty() {
		t.Error("Empty is wrong")
	}

	if v, ok := storage.IntervalFor(3); !ok || v != 2 || storage.Intervals[4] != 12 {
		t.Error("intervals are wrong")
	}

	if _, ok := storage.IntervalFor(2); ok {
		t.Error("IntervalFor(2) accepted a period DSM does not offer")
	}
}

// RestoreScrubbing puts back a plan whose schedule was off, hours included,
// although DSM ignores the hours it is sent while the schedule is off.
func TestRestoreScrubbing(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	before, err := storage.GetScrubbing(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	var night storage.Week
	night[6][23] = true

	// The schedule on with other hours, then off: DSM keeps those hours.
	if err := storage.SetScrubbingPlan(ctx, c, storage.ScrubbingPlan{StartTime: 1, Plan: night, Interval: 2, Enabled: true, RunTimeOption: storage.RunSettingTime}); err != nil {
		t.Fatal(err)
	}

	if err := storage.SetScrubbingPlan(ctx, c, storage.ScrubbingPlan{Plan: before.Plan, RunTimeOption: storage.RunAllTime}); err != nil {
		t.Fatal(err)
	}

	if got, _ := storage.GetScrubbing(ctx, c); got.Plan != night || got.Enabled {
		t.Fatalf("off, the schedule = %+v; want the night hours kept", got)
	}

	p := storage.ScrubbingPlan{StartTime: before.StartTime, Plan: before.Plan, Interval: before.Interval, Enabled: before.Enabled, RunTimeOption: before.RunTimeOption}
	if err := storage.RestoreScrubbing(ctx, c, p); err != nil {
		t.Fatal(err)
	}

	got, err := storage.GetScrubbing(ctx, c)
	if err != nil || got.Plan != before.Plan || got.Enabled || got.Interval != 0 || got.StartTime != 0 || got.RunTimeOption != storage.RunAllTime || got.NextStartTime != 0 {
		t.Fatalf("after the restore = %+v, %v; want %+v", got, err, before)
	}

	// An enabled plan is written as it is, without planning a run.
	p = storage.ScrubbingPlan{StartTime: 99, Plan: night, Interval: 4, Enabled: true, RunTimeOption: storage.RunSettingTime}
	if err := storage.RestoreScrubbing(ctx, c, p); err != nil {
		t.Fatal(err)
	}

	if got, _ := storage.GetScrubbing(ctx, c); !got.Enabled || got.Plan != night || got.Interval != 4 || got.StartTime != 99 || got.NextStartTime != 0 {
		t.Fatalf("after restoring an enabled plan = %+v", got)
	}
}

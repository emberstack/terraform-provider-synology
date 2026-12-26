package acctest

import (
	"context"
	"reflect"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// restoreScrubbing puts back a plan whose schedule was off, hours included,
// although DSM ignores the hours it is sent while the schedule is off.
func TestRestoreScrubbing(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	before, err := readScrubbing(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	var night dsmstorage.Week
	night[6][23] = true

	// The schedule on with other hours, then off: DSM keeps those hours.
	on := dsmstorage.ScrubbingPlan{StartTime: 1, Hours: night, Interval: 2, Enabled: true, RunTimeOption: dsmstorage.RunSettingTime}
	if err := dsmstorage.SetScrubbingPlan(ctx, c, on); err != nil {
		t.Fatal(err)
	}

	if err := dsmstorage.SetScrubbingPlan(ctx, c, before.Plan); err != nil {
		t.Fatal(err)
	}

	if got, err := dsmstorage.GetScrubbing(ctx, c); err != nil || got.Hours != night || got.Enabled {
		t.Fatalf("off, the schedule = %+v, %v; want the night hours kept", got, err)
	}

	if err := restoreScrubbing(ctx, c, before.Plan); err != nil {
		t.Fatal(err)
	}

	if got, err := dsmstorage.GetScrubbing(ctx, c); err != nil || got.Hours != before.Plan.Hours || got.Enabled || got.Interval != 0 ||
		got.StartTime != 0 || got.Limited() || got.NextStartTime != 0 {
		t.Fatalf("after the restore = %+v, %v; want %+v", got, err, before)
	}

	// An enabled plan is written as it is, without planning a run.
	p := dsmstorage.ScrubbingPlan{StartTime: 99, Hours: night, Interval: 4, Enabled: true, RunTimeOption: dsmstorage.RunSettingTime}
	if err := restoreScrubbing(ctx, c, p); err != nil {
		t.Fatal(err)
	}

	if got, err := dsmstorage.GetScrubbing(ctx, c); err != nil || !got.Enabled || got.Hours != night || got.Interval != 4 || got.StartTime != 99 ||
		got.NextStartTime != 0 {
		t.Fatalf("after restoring an enabled plan = %+v, %v", got, err)
	}
}

// ScrubbingSnapshot turns off a malformed schedule a killed run left on, with
// every space scheduled again, and restores that; any other schedule it leaves
// alone and restores as it was.
func TestScrubbingSnapshot(t *testing.T) {
	t.Parallel()

	var night dsmstorage.Week
	night[6][23] = true

	noHours := dsmstorage.Week{}.String()

	for _, tc := range []struct {
		name     string
		plant    func(s *dsmfake.FakeScrubbing)
		leftover bool
	}{
		{"no interval", func(s *dsmfake.FakeScrubbing) { s.Interval = 0 }, true},
		{"no start time", func(s *dsmfake.FakeScrubbing) { s.StartTime = 0 }, true},
		{"no hours", func(s *dsmfake.FakeScrubbing) { s.Plan = noHours }, true},
		{"no interval and no space", func(s *dsmfake.FakeScrubbing) { s.Interval, s.Order = 0, []string{} }, true},
		{"whole", func(*dsmfake.FakeScrubbing) {}, false},
		{"whole, no space", func(s *dsmfake.FakeScrubbing) { s.Order = []string{} }, false},
		{"no hours, any time", func(s *dsmfake.FakeScrubbing) {
			s.Plan, s.RunTimeOption = noHours, dsmstorage.RunAllTime
		}, false},
		{"off", func(s *dsmfake.FakeScrubbing) {
			s.Enabled, s.Interval, s.StartTime, s.RunTimeOption = false, 0, 0, dsmstorage.RunAllTime
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			c, _ := dsmtest.FakeClient(t, f)

			planted := f.Scrubbing()
			spaces := planted.Order
			planted.Enabled, planted.Interval, planted.StartTime = true, 2, 99
			planted.RunTimeOption, planted.Plan = dsmstorage.RunSettingTime, night.String()
			tc.plant(&planted)
			f.SetScrubbing(planted)

			want := planted
			if tc.leftover {
				want.Enabled, want.Interval, want.StartTime, want.RunTimeOption = false, 0, 0, dsmstorage.RunAllTime
				want.Order = spaces
			}

			// The restore runs when this subtest ends.
			t.Run("snapshot", func(t *testing.T) {
				ScrubbingSnapshot(t, c)

				if got := f.Scrubbing(); !reflect.DeepEqual(got, want) {
					t.Errorf("before the test, the schedule = %+v; want %+v", got, want)
				}

				if _, sent := f.LastNewSchedule(); sent != tc.leftover {
					t.Errorf("a plan was written before the test: %t; want %t", sent, tc.leftover)
				}

				p := dsmstorage.ScrubbingPlan{StartTime: 5, Hours: night, Interval: 3, Enabled: true, RunTimeOption: dsmstorage.RunSettingTime}
				if err := dsmstorage.SetScrubbingPlan(context.Background(), c, p); err != nil {
					t.Fatal(err)
				}
			})

			if got := f.Scrubbing(); !reflect.DeepEqual(got, want) {
				t.Errorf("after the test, the schedule = %+v; want %+v", got, want)
			}
		})
	}
}

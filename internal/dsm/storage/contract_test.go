package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the storage APIs answer the calls the provider makes. The
// volume, pool and disk lists and the schedules are read; with writes, each
// schedule is written back as DSM has it, which changes nothing, and then
// changed, which the caller restores.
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
		StartTime: scrubbing.StartTime, Hours: scrubbing.Hours, Interval: scrubbing.Interval, Enabled: scrubbing.Enabled,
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

	if after, err := storage.GetScrubbing(ctx, c); err != nil || after.Hours != scrubbing.Hours || after.Interval != scrubbing.Interval ||
		after.StartTime != scrubbing.StartTime || after.Enabled != scrubbing.Enabled || after.RunTimeOption != scrubbing.RunTimeOption {
		t.Errorf("scrubbing schedule after writing it back = %+v, %v; was %+v", after, err, scrubbing)
	}

	if after, err := storage.GetDedupe(ctx, c); err != nil || after != dedupe {
		t.Errorf("dedupe plan after writing it back differs: %v", err)
	}

	scrubbingContract(t, c, scrubbing.Hours)
	oddScrubbingContract(t, c, spaces, scrubbing.Order)

	// A reclamation window without an hour is kept as sent.
	never := storage.Reclaim{RunTimeOption: storage.RunSettingTime}
	if err := storage.SetReclaim(ctx, c, never); err != nil {
		t.Errorf("write an empty space reclamation window: %v", err)
	}

	if after, err := storage.GetReclaim(ctx, c); err != nil || after != never {
		t.Errorf("space reclamation schedule after an empty window = %+v, %v; want %+v", after, err, never)
	}
}

// scrubbingContract is what DSM keeps of a scrubbing plan while the schedule
// is off and on; hours are the ones it has. No write plans a run: none asks
// for a new schedule, and the start time is a year ahead.
func scrubbingContract(t *testing.T, c *client.Client, hours storage.Week) {
	t.Helper()

	ctx := context.Background()

	var night storage.Week
	night[6][23] = true

	plan := storage.ScrubbingPlan{
		StartTime: time.Now().AddDate(1, 0, 0).Unix(), Hours: night, Interval: 2, RunTimeOption: storage.RunSettingTime,
	}

	write := func(enabled bool) storage.Scrubbing {
		t.Helper()

		plan.Enabled = enabled
		if err := storage.SetScrubbingPlan(ctx, c, plan); err != nil {
			t.Fatalf("write a scrubbing plan, enabled %t: %v", enabled, err)
		}

		got, err := storage.GetScrubbing(ctx, c)
		if err != nil {
			t.Fatalf("scrubbing schedule after a plan, enabled %t: %v", enabled, err)
		}

		return got
	}

	off := func(got storage.Scrubbing, hours storage.Week) bool {
		return !got.Enabled && got.Interval == 0 && got.StartTime == 0 && got.NextStartTime == 0 && !got.Limited() && got.Hours == hours
	}

	if got := write(false); !off(got, hours) {
		t.Errorf("a plan written off reads back as %+v; want it discarded and the hours %s kept", got, hours)
	}

	if got := write(true); !got.Enabled || got.Interval != plan.Interval || got.StartTime != plan.StartTime || !got.Limited() ||
		got.Hours != night || got.NextStartTime != 0 {
		t.Errorf("a plan written on, without a new schedule, reads back as %+v; want %+v and no next run", got, plan)
	}

	plan.Hours = hours

	if got := write(false); !off(got, night) {
		t.Errorf("turned off, the schedule = %+v; want only the hours %s kept", got, night)
	}
}

// oddScrubbingContract is what DSM makes of schedules Storage Manager never
// sends: it stores a plan without hours, an interval or a start time as sent,
// answers 117 for a space it does not know, and applies an order without a
// space, answering 117 while the plan has no interval. The next run is not
// compared: DSM picks one itself, the first of the next month, once it has
// taken a changed order. Turning the schedule off, as the tests' snapshot does
// where it was off, clears it.
func oddScrubbingContract(t *testing.T, c *client.Client, spaces []storage.Space, order []string) {
	t.Helper()

	ctx := context.Background()

	if err := storage.SetScrubbingSpaces(ctx, c, spaces, []string{"/dev/tfacc-none"}); client.ErrorCode(err) != 117 {
		t.Errorf("scheduling a space DSM does not have: %v; want code 117", err)
	}

	var night storage.Week
	night[6][23] = true

	start := time.Now().AddDate(1, 0, 0).Unix()

	for _, tc := range []struct {
		what    string
		plan    storage.ScrubbingPlan
		noSpace int
	}{
		{"without hours", storage.ScrubbingPlan{StartTime: start, Interval: 2}, 0},
		{"without a start", storage.ScrubbingPlan{Hours: night, Interval: 2}, 0},
		{"without an interval", storage.ScrubbingPlan{StartTime: start, Hours: night}, 117},
	} {
		what, p := tc.what, tc.plan
		p.Enabled, p.RunTimeOption = true, storage.RunSettingTime
		if err := storage.SetScrubbingPlan(ctx, c, p); err != nil {
			t.Errorf("a plan %s: %v", what, err)
		}

		if got, err := storage.GetScrubbing(ctx, c); err != nil || !got.Enabled || !got.Limited() || got.StartTime != p.StartTime ||
			got.Interval != p.Interval || got.Hours != p.Hours {
			t.Errorf("a plan %s reads back as %+v, %v; want %+v", what, got, err, p)
		}

		if err := storage.SetScrubbingSpaces(ctx, c, spaces, nil); client.ErrorCode(err) != tc.noSpace {
			t.Errorf("scheduling no space with a plan %s: %v; want code %d", what, err, tc.noSpace)
		}

		if got, err := storage.GetScrubbing(ctx, c); err != nil || len(got.Order) != 0 {
			t.Errorf("after scheduling no space, the order is %v, %v; want none", got.Order, err)
		}
	}

	if err := storage.SetScrubbingSpaces(ctx, c, spaces, order); err != nil {
		t.Errorf("scheduling the spaces again: %v", err)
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

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Storage.", "SYNO.Storage.CGI.Storage.", "SYNO.Storage.CGI.BtrfsDedupe.")
}

// TestAccStorageContract reads only, so it needs no write opt-in.
func TestAccStorageContract(t *testing.T) {
	acctest.PreCheck(t)

	c := acctest.Client(t)
	contract(t, c, acctest.ShareVolume(t, c), false)
}

// TestAccStorageScheduleContract writes the schedules, so it is a settings
// test.
func TestAccStorageScheduleContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c := acctest.Client(t)
	acctest.ScrubbingSnapshot(t, c)
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (storage.Week, error) { return storage.GetDedupe(ctx, c) },
		func(ctx context.Context, w storage.Week) error { return storage.SetDedupe(ctx, c, w) })
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (storage.Reclaim, error) { return storage.GetReclaim(ctx, c) },
		func(ctx context.Context, r storage.Reclaim) error { return storage.SetReclaim(ctx, c, r) })

	contract(t, c, acctest.ShareVolume(t, c), true)
}

// smartTestContract is how the test scheduler answers the calls the provider
// makes. Its one task is off whenever its schedule could be due, on only while
// it is set for a date far ahead, and never run.
func smartTestContract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	name := func(suffix string) string { return dsmtest.Prefix + token + "-" + suffix }
	far := storage.SmartTestSchedule{Frequency: storage.SmartTestDate, Date: "2028-06-15", DateRepeat: "none", Hour: 3, Minute: 30}

	kept, err := storage.SmartTestDefaults(ctx, c)
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}

	if kept.Owner != "root" || kept.AdvRange == "" || kept.Date == "" || kept.Days == "" || kept.Repeat == nil {
		t.Errorf("defaults = %+v; want the owner root, a range of IronWolf tests, a date, days and a repeat", kept)
	}

	before, err := storage.SmartTests(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	// A create answers without an id; the list names the task.
	spec := storage.SmartTestSpec{Name: name("a"), Enabled: false, Style: storage.SmartTestStyleQuick, Schedule: far}
	if err := storage.CreateSmartTest(ctx, c, spec); err != nil {
		t.Fatalf("create: %v", err)
	}

	made, err := storage.SmartTestsNamed(ctx, c, spec.Name)
	if err != nil || len(made) != 1 {
		t.Fatalf("tasks named %s after create = %+v, %v; want one", spec.Name, made, err)
	}

	id := made[0].ID

	for _, l := range before {
		if l.ID == id {
			t.Errorf("the new task has id %d, which a task had before the create", id)
		}
	}

	read := func(what string, want storage.SmartTestSpec) storage.SmartTest {
		t.Helper()

		l, found, err := storage.FindSmartTest(ctx, c, id)
		if err != nil || !found {
			t.Fatalf("%s: find = %v, %v", what, found, err)
		}

		got, err := storage.GetSmartTest(ctx, c, id)
		if err != nil {
			t.Fatalf("%s: get: %v", what, err)
		}

		if l.Name != want.Name || l.Enabled == nil || *l.Enabled != want.Enabled {
			t.Errorf("%s: listed %+v; want name %s and enabled %v", what, l, want.Name, want.Enabled)
		}

		if got.Name != want.Name || got.Enabled != want.Enabled || got.Style != want.Style ||
			got.TestType != storage.SmartTestTypeSmart || got.Range != storage.SmartTestRangeAll {
			t.Errorf("%s: task %+v; want %+v, a S.M.A.R.T. test of every drive", what, got, want)
		}

		if got.Schedule == nil || !got.Schedule.Equal(want.Schedule) {
			t.Errorf("%s: schedule %+v (%v); want %+v", what, got.Schedule, got.ScheduleErr, want.Schedule)
		}

		return got
	}

	current := read("after create", spec)

	// The names of test tasks are unique: a second create is refused and
	// makes nothing.
	if err := storage.CreateSmartTest(ctx, c, spec); client.ErrorCode(err) != storage.CodeSmartTestFailed {
		t.Errorf("create of a taken name: %v; want code %d", err, storage.CodeSmartTestFailed)
	}

	if same, err := storage.SmartTestsNamed(ctx, c, spec.Name); err != nil || len(same) != 1 {
		t.Errorf("tasks named %s after a second create = %+v, %v; want one", spec.Name, same, err)
	}

	// set writes the whole task: it turns it on and off, renames it in
	// place and changes the test and the schedule.
	spec.Enabled = true
	if err := storage.SetSmartTest(ctx, c, current, spec); err != nil {
		t.Fatalf("set on: %v", err)
	}

	current = read("after set on", spec)

	spec = storage.SmartTestSpec{
		Name: name("b"), Enabled: false, Style: storage.SmartTestStyleExtended,
		Schedule: storage.SmartTestSchedule{
			Frequency: storage.SmartTestDate, Date: "2028-06-15", DateRepeat: "every_3_months", Hour: 1, Minute: 5, RepeatHours: 2, RepeatUntilHour: 21,
		},
	}
	if err := storage.SetSmartTest(ctx, c, current, spec); err != nil {
		t.Fatalf("set renamed, extended, off: %v", err)
	}

	current = read("after set renamed", spec)

	if gone, err := storage.SmartTestsNamed(ctx, c, name("a")); err != nil || len(gone) != 0 {
		t.Errorf("tasks of the old name after a rename = %+v, %v; want none", gone, err)
	}

	// On days of the week DSM stores no repeat, whatever it was sent.
	spec.Schedule = storage.SmartTestSchedule{Frequency: storage.SmartTestWeekly, DaysOfWeek: []string{"friday", "monday"}, DateRepeat: "none", Hour: 4}
	if err := storage.SetSmartTest(ctx, c, current, spec); err != nil {
		t.Fatalf("set weekly: %v", err)
	}

	current = read("after set weekly", spec)

	if current.Kept.Repeat == nil || *current.Kept.Repeat != 0 || current.Kept.Days != "1,5" || current.Kept.Date == "" {
		t.Errorf("a weekly schedule keeps %+v; want repeat 0, days 1,5 and a date", current.Kept)
	}

	spec.Schedule = far
	if err := storage.SetSmartTest(ctx, c, current, spec); err != nil {
		t.Fatalf("set back to a date: %v", err)
	}

	current = read("after set back to a date", spec)

	// Delete, then every call that names the id is refused and makes
	// nothing.
	if err := storage.DeleteSmartTest(ctx, c, id); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, found, err := storage.FindSmartTest(ctx, c, id); err != nil || found {
		t.Errorf("find after delete = %v, %v; want not found", found, err)
	}

	for what, err := range map[string]error{
		"delete again":     storage.DeleteSmartTest(ctx, c, id),
		"set of a deleted": storage.SetSmartTest(ctx, c, current, spec),
	} {
		if client.ErrorCode(err) != storage.CodeSmartTestFailed {
			t.Errorf("%s task: %v; want code %d", what, err, storage.CodeSmartTestFailed)
		}
	}

	if _, err := storage.GetSmartTest(ctx, c, id); client.ErrorCode(err) != storage.CodeSmartTestFailed {
		t.Errorf("get of a deleted task: %v; want code %d", err, storage.CodeSmartTestFailed)
	}

	if left, err := storage.SmartTestsNamed(ctx, c, spec.Name); err != nil || len(left) != 0 {
		t.Errorf("tasks named %s after a set of a deleted one = %+v, %v; want none", spec.Name, left, err)
	}
}

func TestStorageSmartTestContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	smartTestContract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Storage.CGI.Smart.")
}

// TestAccStorageSmartTestContract creates, changes and deletes one tfacc-
// test task. It is a plain write test: it changes no setting.
func TestAccStorageSmartTestContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.SmartTestTasks)

	smartTestContract(t, c, token)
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

	if v, ok := storage.IntervalFor(3); !ok || v != 2 || storage.Intervals[4] != 12 {
		t.Error("intervals are wrong")
	}

	if _, ok := storage.IntervalFor(2); ok {
		t.Error("IntervalFor(2) accepted a period DSM does not offer")
	}
}

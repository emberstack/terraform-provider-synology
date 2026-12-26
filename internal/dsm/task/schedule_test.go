package task_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/task"
)

func object(t *testing.T, raw string) dsm.Object {
	t.Helper()

	var o dsm.Object
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatal(err)
	}

	return o
}

// TestScheduleRoundTrip encodes every shape the provider writes and decodes
// DSM's form of it back to the same schedule.
func TestScheduleRoundTrip(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		s    task.Schedule
		wire map[string]any
	}{
		{
			task.Schedule{Frequency: "daily", DateRepeat: "none", Hour: 4, Minute: 30},
			map[string]any{"date_type": 0, "repeat_date": 1001, "week_day": "0,1,2,3,4,5,6", "hour": 4, "minute": 30, "last_work_hour": 4},
		},
		{
			task.Schedule{Frequency: "weekly", DaysOfWeek: []string{"friday", "monday"}, DateRepeat: "none", Hour: 3},
			map[string]any{"date_type": 0, "repeat_date": 1002, "week_day": "1,5", "monthly_week": []string{}},
		},
		{
			task.Schedule{Frequency: "monthly", DaysOfWeek: []string{"sunday"}, WeeksOfMonth: []string{"last", "first"}, DateRepeat: "none", Hour: 2},
			map[string]any{"repeat_date": 1003, "week_day": "0", "monthly_week": []string{"first", "last"}},
		},
		{
			task.Schedule{Frequency: "date", Date: "2027-01-05", DateRepeat: "every_3_months", Hour: 5},
			map[string]any{"date_type": 1, "date": "2027/1/5", "repeat_date": 5},
		},
		{
			task.Schedule{Frequency: "daily", DateRepeat: "none", RepeatMinutes: 5, RepeatUntilHour: 23},
			map[string]any{"repeat_min": 5, "repeat_hour": 0, "last_work_hour": 23},
		},
		{
			task.Schedule{Frequency: "daily", DateRepeat: "none", Hour: 1, RepeatHours: 2, RepeatUntilHour: 21},
			map[string]any{"repeat_min": 0, "repeat_hour": 2, "last_work_hour": 21},
		},
	} {
		t.Run(fmt.Sprintf("%+v", tc.s), func(t *testing.T) {
			t.Parallel()

			wire, err := tc.s.Encode()
			if err != nil {
				t.Fatal(err)
			}

			for k, v := range tc.wire {
				if fmt.Sprint(wire[k]) != fmt.Sprint(v) {
					t.Errorf("%s = %v, want %v", k, wire[k], v)
				}
			}

			if _, ok := wire["version"]; ok {
				t.Error("encode sent version, which DSM's UI never sends")
			}

			if _, ok := wire["date"]; ok != (tc.s.Frequency == "date") {
				t.Errorf("date sent = %v", ok)
			}

			if _, ok := wire["week_day"]; ok == (tc.s.Frequency == "date") {
				t.Errorf("week_day sent = %v", ok)
			}

			// DSM answers get with a date and a week_day in every shape.
			if _, ok := wire["date"]; !ok {
				wire["date"] = "2026/12/5"
			}

			if _, ok := wire["week_day"]; !ok {
				wire["week_day"] = "0,1,2,3,4,5,6"
			}

			wire["version"] = 4

			raw, _ := json.Marshal(wire)

			got, err := task.DecodeSchedule(object(t, string(raw)))
			if err != nil || !got.Equal(tc.s) {
				t.Errorf("decode = %+v, %v; want %+v", got, err, tc.s)
			}
		})
	}
}

func TestDecodeScheduleKeepsWhatDSMStores(t *testing.T) {
	t.Parallel()

	// DSM stores numbers its UI never offers; they read as they are, and are
	// written the same way.
	got, err := task.DecodeSchedule(object(t, `{"date_type":0,"repeat_date":1001,"week_day":"0,1,2,3,4,5,6","hour":24,"minute":0,
		"repeat_min":7,"repeat_hour":2,"last_work_hour":24,"monthly_week":[]}`))
	want := task.Schedule{Frequency: "daily", DateRepeat: "none", Hour: 24, RepeatMinutes: 7, RepeatHours: 2, RepeatUntilHour: 24}

	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decode = %+v, %v; want %+v", got, err, want)
	}

	wire, err := got.Encode()
	if err != nil {
		t.Fatalf("encode refused what DSM stores: %v", err)
	}

	for k, v := range map[string]any{"hour": 24, "minute": 0, "repeat_min": 7, "repeat_hour": 2, "last_work_hour": 24} {
		if fmt.Sprint(wire[k]) != fmt.Sprint(v) {
			t.Errorf("%s = %v, want %v", k, wire[k], v)
		}
	}
}

func TestDecodeScheduleRefusals(t *testing.T) {
	t.Parallel()

	base := `"hour":1,"minute":0,"repeat_min":0,"repeat_hour":0,"last_work_hour":1,"monthly_week":[]`

	for raw, want := range map[string]string{
		`{"date_type":2,"repeat_date":0,` + base + `}`:                                                                                    "date_type 2",
		`{"date_type":0,"repeat_date":1004,"week_day":"1",` + base + `}`:                                                                  "repeat_date 1004",
		`{"date_type":1,"repeat_date":4,"date":"2027/1/1",` + base + `}`:                                                                  "repeat_date 4 on a date",
		`{"date_type":0,"repeat_date":1001,"week_day":"1,3",` + base + `}`:                                                                "daily on some days",
		`{"date_type":0,"repeat_date":1002,"week_day":"8",` + base + `}`:                                                                  "not a list of day numbers",
		`{"date_type":0,"repeat_date":1002,` + base + `}`:                                                                                 "no week_day",
		`{"date_type":1,"repeat_date":0,` + base + `}`:                                                                                    "no date",
		`{"date_type":1,"repeat_date":0,"date":"2027-01-01",` + base + `}`:                                                                "not year/month/day",
		`{"date_type":0,"repeat_date":1001,"week_day":"0,1,2,3,4,5,6"}`:                                                                   "it has no",
		`{"repeat_date":1001,` + base + `}`:                                                                                               "no date_type",
		`{"date_type":0,"week_day":"1",` + base + `}`:                                                                                     "no repeat_date",
		strings.Replace(`{"date_type":0,"repeat_date":1003,"week_day":"1",`+base+`}`, `"monthly_week":[]`, `"monthly_week":["sixth"]`, 1): "unknown week",
		strings.Replace(`{"date_type":0,"repeat_date":1003,"week_day":"1",`+base+`}`, `"monthly_week":[]`, `"monthly_week":"first"`, 1):   "not a list of weeks",
	} {
		_, err := task.DecodeSchedule(object(t, raw))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("decode %s = %v; want an error with %q", raw, err, want)
		}
	}
}

func TestScheduleValidate(t *testing.T) {
	t.Parallel()

	for _, ok := range []task.Schedule{
		{Frequency: "daily", DateRepeat: "none", Hour: 1},
		{Frequency: "daily", DateRepeat: "none", Hour: 24, Minute: 60},
		{Frequency: "daily", DateRepeat: "none", Hour: 5, Minute: 5, RepeatMinutes: 7, RepeatUntilHour: 5},
		{Frequency: "daily", DateRepeat: "none", Hour: 20, RepeatHours: 4, RepeatUntilHour: 23},
		{Frequency: "daily", DateRepeat: "none", Hour: 1, RepeatMinutes: 5, RepeatHours: 2, RepeatUntilHour: 4},
	} {
		if p := ok.Validate(); len(p) != 0 {
			t.Errorf("Validate(%+v) = %v; want no problem", ok, p)
		}
	}

	for _, tc := range []struct {
		s    task.Schedule
		attr string
	}{
		{task.Schedule{Frequency: "yearly", DateRepeat: "none"}, "frequency"},
		{task.Schedule{Frequency: "weekly", DateRepeat: "none"}, "days_of_week"},
		{task.Schedule{Frequency: "date", Date: "2027-1-1", DateRepeat: "none"}, "date"},
		{task.Schedule{Frequency: "daily", Date: "2027-01-01", DateRepeat: "none"}, "date"},
		{task.Schedule{Frequency: "daily", DateRepeat: "weekly"}, "date_repeat"},
		{task.Schedule{Frequency: "monthly", DaysOfWeek: []string{"monday"}, WeeksOfMonth: []string{"sixth"}, DateRepeat: "none"}, "weeks_of_month"},
		{task.Schedule{Frequency: "weekly", DaysOfWeek: []string{"monday"}, WeeksOfMonth: []string{"first"}, DateRepeat: "none"}, "weeks_of_month"},
		{task.Schedule{Frequency: "daily", DateRepeat: "none", Hour: 5, RepeatUntilHour: 7}, "repeat_until_hour"},
		{task.Schedule{Frequency: "daily", DateRepeat: "none", Hour: 5, RepeatMinutes: 7, RepeatUntilHour: 4}, "repeat_until_hour"},
		{task.Schedule{Frequency: "daily", DateRepeat: "none", Hour: -1}, "hour"},
	} {
		problems := tc.s.Validate()
		if len(problems) == 0 || problems[0].Attribute != tc.attr {
			t.Errorf("Validate(%+v) = %v; want a problem with %s", tc.s, problems, tc.attr)
		}

		if _, err := tc.s.Encode(); err == nil {
			t.Errorf("Encode(%+v) accepted an invalid schedule", tc.s)
		}
	}
}

func TestDepends(t *testing.T) {
	t.Parallel()

	if got := task.EncodeDepends([]string{"a", "b c"}); got != "[a][b c]" {
		t.Errorf("EncodeDepends = %q", got)
	}

	if got := task.EncodeDepends(nil); got != "" {
		t.Errorf("EncodeDepends(nil) = %q", got)
	}

	for raw, want := range map[string][]string{"[a][b c]": {"a", "b c"}, "[a]": {"a"}, "": nil, "a": nil} {
		if got := task.DecodeDepends(raw); !reflect.DeepEqual(got, want) {
			t.Errorf("DecodeDepends(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestRun(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		run             task.Run
		running, failed bool
	}{
		{task.Run{ExitType: "running"}, true, false},
		{task.Run{ExitType: "normal"}, false, false},
		{task.Run{ExitType: "by_signal", ExitCode: 3}, false, true},
		{task.Run{ExitType: "stop"}, false, true},
	} {
		if tc.run.Running() != tc.running || tc.run.Failed() != tc.failed {
			t.Errorf("%+v: running %v, failed %v", tc.run, tc.run.Running(), tc.run.Failed())
		}
	}

	if s := (task.Run{Start: "a", Stop: "b", ExitType: "normal"}).String(); !strings.Contains(s, "exit code 0") {
		t.Errorf("String = %q", s)
	}
}

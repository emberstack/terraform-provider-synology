package storage_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
)

func smartObject(t *testing.T, raw string) dsm.Object {
	t.Helper()

	var o dsm.Object
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatal(err)
	}

	return o
}

// kept is what DSM answers for a new task: a date, every day and a monthly
// repeat.
func kept() storage.SmartTestKept {
	repeat := int64(1)

	return storage.SmartTestKept{Owner: "root", AdvRange: "all", Date: "2027/1/1", Days: "0,1,2,3,4,5,6", Repeat: &repeat}
}

// TestSmartTestScheduleRoundTrip encodes every shape the provider writes and
// decodes DSM's form of it back to the same schedule.
func TestSmartTestScheduleRoundTrip(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		s    storage.SmartTestSchedule
		wire map[string]any
	}{
		{
			storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"sunday"}, DateRepeat: "none"},
			map[string]any{"date_type": 0, "week_name": "0", "date": "2027/1/1", "repeat": 1, "hour": 0, "min": 0, "repeat_hour": 0, "repeat_min": 0, "last_work_hour": 0},
		},
		{
			storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"friday", "monday"}, DateRepeat: "none", Hour: 3, Minute: 30},
			map[string]any{"date_type": 0, "week_name": "1,5", "hour": 3, "min": 30, "last_work_hour": 3},
		},
		{
			storage.SmartTestSchedule{Frequency: "date", Date: "2027-02-01", DateRepeat: "monthly"},
			map[string]any{"date_type": 1, "date": "2027/2/1", "repeat": 1, "week_name": "0,1,2,3,4,5,6"},
		},
		{
			storage.SmartTestSchedule{Frequency: "date", Date: "2027-12-31", DateRepeat: "every_3_months", Hour: 22},
			map[string]any{"date": "2027/12/31", "repeat": 5, "last_work_hour": 22},
		},
		{
			storage.SmartTestSchedule{Frequency: "date", Date: "2027-06-15", DateRepeat: "none", Hour: 1},
			map[string]any{"repeat": 0},
		},
		{
			storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: storage.Days, DateRepeat: "none", Hour: 1, RepeatHours: 2, RepeatUntilHour: 21},
			map[string]any{"week_name": "0,1,2,3,4,5,6", "repeat_hour": 2, "repeat_min": 0, "last_work_hour": 21},
		},
	} {
		t.Run(fmt.Sprintf("%+v", tc.s), func(t *testing.T) {
			t.Parallel()

			wire, err := tc.s.Encode(kept())
			if err != nil {
				t.Fatal(err)
			}

			for k, v := range tc.wire {
				if fmt.Sprint(wire[k]) != fmt.Sprint(v) {
					t.Errorf("%s = %v, want %v", k, wire[k], v)
				}
			}

			raw, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}

			got, err := storage.DecodeSmartTestSchedule(smartObject(t, string(raw)))
			if err != nil {
				t.Fatal(err)
			}

			if !got.Equal(tc.s) {
				t.Errorf("decoded %+v, want %+v", got, tc.s)
			}
		})
	}
}

// TestSmartTestScheduleKept checks that a field DSM did not return is left out
// of the write, not sent empty.
func TestSmartTestScheduleKept(t *testing.T) {
	t.Parallel()

	weekly, err := storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"monday"}, DateRepeat: "none"}.Encode(storage.SmartTestKept{})
	if err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{"date", "repeat"} {
		if _, ok := weekly[key]; ok {
			t.Errorf("a weekly schedule sends %s, which DSM never returned", key)
		}
	}

	onDate, err := storage.SmartTestSchedule{Frequency: "date", Date: "2027-02-01", DateRepeat: "none"}.Encode(storage.SmartTestKept{})
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := onDate["week_name"]; ok {
		t.Error("a schedule on a date sends week_name, which DSM never returned")
	}
}

// TestSmartTestScheduleDecode reads the schedules DSM 7.4.1 answers for a
// weekly task and for one on a date.
func TestSmartTestScheduleDecode(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		raw  string
		want storage.SmartTestSchedule
	}{
		{
			"weekly keeps a date and a repeat",
			`{"date":"2027/1/1","date_type":0,"hour":0,"last_work_hour":0,"min":0,"monthly_week":[],"next_trigger_time":"2027-01-03 00:00",
			  "repeat":0,"repeat_hour":0,"repeat_hour_store_config":null,"repeat_min":0,"repeat_min_store_config":null,"week_name":"0"}`,
			storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"sunday"}, DateRepeat: "none"},
		},
		{
			"a date keeps every day",
			`{"date":"2027/1/1","date_type":1,"hour":0,"last_work_hour":0,"min":0,"monthly_week":[],"next_trigger_time":"2027-02-01 00:00",
			  "repeat":1,"repeat_hour":0,"repeat_hour_store_config":null,"repeat_min":0,"repeat_min_store_config":null,"week_name":"0,1,2,3,4,5,6"}`,
			storage.SmartTestSchedule{Frequency: "date", Date: "2027-01-01", DateRepeat: "monthly"},
		},
		{
			"an hourly repeat",
			`{"date":"2027/1/1","date_type":0,"hour":2,"last_work_hour":20,"min":15,"repeat":0,"repeat_hour":6,"repeat_min":0,"week_name":"6,0"}`,
			storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"saturday", "sunday"}, DateRepeat: "none", Hour: 2, Minute: 15, RepeatHours: 6, RepeatUntilHour: 20},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := storage.DecodeSmartTestSchedule(smartObject(t, tc.raw))
			if err != nil {
				t.Fatal(err)
			}

			if !got.Equal(tc.want) {
				t.Errorf("decoded %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestSmartTestScheduleDecodeRefuses reads shapes the provider has no form
// for as errors, never as a guess.
func TestSmartTestScheduleDecodeRefuses(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]string{
		`{"date_type":0,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0}`:                                  "no week_name",
		`{"date_type":0,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"week_name":""}`:                   "no day of the week",
		`{"date_type":0,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"week_name":"7"}`:                  "not a list of day numbers",
		`{"date_type":0,"hour":0,"min":0,"repeat_hour":0,"repeat_min":5,"last_work_hour":0,"week_name":"0"}`:                  "every 5 minutes",
		`{"date_type":1,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"repeat":4,"date":"2027/1/1"}`:     "repeat 4 on a date",
		`{"date_type":1,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"repeat":1}`:                       "no date",
		`{"date_type":1,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"repeat":1,"date":"2027-01-01"}`:   "not year/month/day",
		`{"date_type":2,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"week_name":"0"}`:                  "date_type 2",
		`{"date_type":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"week_name":"0"}`:                           "no hour",
		`{"date_type":1,"hour":0,"min":0,"repeat_hour":0,"repeat_min":0,"last_work_hour":0,"date":"2027/1/1","week_name":""}`: "no repeat",
	} {
		_, err := storage.DecodeSmartTestSchedule(smartObject(t, raw))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want one saying %q", raw, err, want)
		}
	}
}

// TestSmartTestScheduleValidate names the attribute of every value Encode
// refuses.
func TestSmartTestScheduleValidate(t *testing.T) {
	t.Parallel()

	weekly := storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"monday"}, DateRepeat: "none"}
	onDate := storage.SmartTestSchedule{Frequency: "date", Date: "2027-01-31", DateRepeat: "none"}

	with := func(s storage.SmartTestSchedule, change func(*storage.SmartTestSchedule)) storage.SmartTestSchedule {
		s.DaysOfWeek = append([]string(nil), s.DaysOfWeek...)
		change(&s)

		return s
	}

	for _, tc := range []struct {
		name string
		s    storage.SmartTestSchedule
		attr string
	}{
		{"weekly", weekly, ""},
		{"date", onDate, ""},
		{"repeat to the last hour", with(weekly, func(s *storage.SmartTestSchedule) { s.Hour, s.RepeatHours, s.RepeatUntilHour = 1, 23, 23 }), ""},
		{"until hour equal to hour without a repeat", with(weekly, func(s *storage.SmartTestSchedule) { s.Hour, s.RepeatUntilHour = 4, 4 }), ""},
		{"unknown frequency", with(weekly, func(s *storage.SmartTestSchedule) { s.Frequency = "daily" }), "frequency"},
		{"weekly without days", with(weekly, func(s *storage.SmartTestSchedule) { s.DaysOfWeek = nil }), "days_of_week"},
		{"unknown day", with(weekly, func(s *storage.SmartTestSchedule) { s.DaysOfWeek = []string{"funday"} }), "days_of_week"},
		{"days on a date", with(onDate, func(s *storage.SmartTestSchedule) { s.DaysOfWeek = []string{"monday"} }), "days_of_week"},
		{"date on weekly", with(weekly, func(s *storage.SmartTestSchedule) { s.Date = "2027-01-31" }), "date"},
		{"malformed date", with(onDate, func(s *storage.SmartTestSchedule) { s.Date = "31/01/2027" }), "date"},
		{"unknown repeat", with(onDate, func(s *storage.SmartTestSchedule) { s.DateRepeat = "weekly" }), "date_repeat"},
		{"repeat on weekly", with(weekly, func(s *storage.SmartTestSchedule) { s.DateRepeat = "monthly" }), "date_repeat"},
		{"hour 24", with(weekly, func(s *storage.SmartTestSchedule) { s.Hour = 24 }), "hour"},
		{"negative minute", with(weekly, func(s *storage.SmartTestSchedule) { s.Minute = -1 }), "minute"},
		{"minute 60", with(weekly, func(s *storage.SmartTestSchedule) { s.Minute = 60 }), "minute"},
		{"repeat every 24 hours", with(weekly, func(s *storage.SmartTestSchedule) { s.RepeatHours, s.RepeatUntilHour = 24, 23 }), "repeat_every_hours"},
		{"until hour without a repeat", with(weekly, func(s *storage.SmartTestSchedule) { s.Hour, s.RepeatUntilHour = 4, 9 }), "repeat_until_hour"},
		{"until hour before hour", with(weekly, func(s *storage.SmartTestSchedule) { s.Hour, s.RepeatHours, s.RepeatUntilHour = 9, 2, 4 }), "repeat_until_hour"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			problems := tc.s.Validate()

			switch {
			case tc.attr == "" && len(problems) > 0:
				t.Errorf("refused: %+v", problems)
			case tc.attr != "" && (len(problems) == 0 || problems[0].Attribute != tc.attr):
				t.Errorf("problems %+v, want one on %s", problems, tc.attr)
			}

			if _, err := tc.s.Encode(kept()); (err != nil) != (tc.attr != "") {
				t.Errorf("Encode error %v, with problems %+v", err, problems)
			}
		})
	}
}

// TestSmartTestScheduleEqual compares days as a set.
func TestSmartTestScheduleEqual(t *testing.T) {
	t.Parallel()

	a := storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"friday", "monday", "monday"}, DateRepeat: "none", Hour: 3}
	b := storage.SmartTestSchedule{Frequency: "weekly", DaysOfWeek: []string{"monday", "friday"}, DateRepeat: "none", Hour: 3}

	if !a.Equal(b) {
		t.Error("the same days in another order compare as different")
	}

	b.Hour = 4
	if a.Equal(b) {
		t.Error("another hour compares as equal")
	}
}

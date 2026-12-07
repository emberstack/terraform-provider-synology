package task

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Frequencies of a schedule.
const (
	FrequencyDaily   = "daily"
	FrequencyWeekly  = "weekly"
	FrequencyMonthly = "monthly"
	FrequencyDate    = "date"
)

// Frequencies lists every frequency.
var Frequencies = []string{FrequencyDaily, FrequencyWeekly, FrequencyMonthly, FrequencyDate}

// Weekdays are the days of the week, in DSM's numbering: 0 is Sunday.
var Weekdays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

// WeeksOfMonth are the weeks a monthly schedule can name, in DSM's order.
var WeeksOfMonth = []string{"first", "second", "third", "fourth", "fifth", "last"}

// DateRepeats are how a schedule on a date repeats, with DSM's codes.
var DateRepeats = map[string]int64{"none": 0, "monthly": 1, "every_3_months": 5, "every_6_months": 3, "yearly": 2}

// DateRepeatNames lists DateRepeats in DSM's order.
var DateRepeatNames = []string{"none", "monthly", "every_3_months", "every_6_months", "yearly"}

// RepeatMinutes are the minute intervals DSM offers a script task.
var RepeatMinutes = []int64{1, 5, 10, 15, 20, 30}

const (
	weekdayDaily  = 1001
	weekdayWeekly = 1002
	weekdayMonth  = 1003

	dateLayout = "2006-01-02"
)

// Schedule is when a scheduled task runs, in the shapes DSM's UI offers.
type Schedule struct {
	// Frequency is daily, weekly or monthly on days of the week, or date: on
	// a date, repeated by DateRepeat.
	Frequency string
	// DaysOfWeek are weekday names (weekly and monthly).
	DaysOfWeek []string
	// WeeksOfMonth are the weeks of the month (monthly).
	WeeksOfMonth []string
	// Date is the first run's date, YYYY-MM-DD (date).
	Date string
	// DateRepeat is how a date schedule repeats; "none" otherwise.
	DateRepeat string
	Hour       int64
	Minute     int64
	// RepeatMinutes and RepeatHours repeat the task on its days, from Hour,
	// until RepeatUntilHour; zero means no repeat. At most one is set.
	RepeatMinutes   int64
	RepeatHours     int64
	RepeatUntilHour int64
}

// Problem is a schedule value the provider refuses, with the attribute it
// concerns.
type Problem struct {
	Attribute string
	Message   string
}

// Validate returns every problem with s; none means Encode will accept it.
func (s Schedule) Validate() []Problem {
	var out []Problem

	add := func(attr, format string, args ...any) {
		out = append(out, Problem{Attribute: attr, Message: fmt.Sprintf(format, args...)})
	}

	if !slices.Contains(Frequencies, s.Frequency) {
		add("frequency", "must be one of %s", strings.Join(Frequencies, ", "))
		return out
	}

	weekdays := s.Frequency == FrequencyWeekly || s.Frequency == FrequencyMonthly

	switch {
	case weekdays && len(s.DaysOfWeek) == 0:
		add("days_of_week", "is required with frequency %q", s.Frequency)
	case !weekdays && len(s.DaysOfWeek) > 0:
		add("days_of_week", "applies to frequencies weekly and monthly only")
	}

	for _, d := range s.DaysOfWeek {
		if !slices.Contains(Weekdays, d) {
			add("days_of_week", "%q is not a day of the week; use %s", d, strings.Join(Weekdays, ", "))
		}
	}

	switch {
	case s.Frequency == FrequencyMonthly && len(s.WeeksOfMonth) == 0:
		add("weeks_of_month", "is required with frequency monthly")
	case s.Frequency != FrequencyMonthly && len(s.WeeksOfMonth) > 0:
		add("weeks_of_month", "applies to frequency monthly only")
	}

	for _, w := range s.WeeksOfMonth {
		if !slices.Contains(WeeksOfMonth, w) {
			add("weeks_of_month", "%q is not a week of the month; use %s", w, strings.Join(WeeksOfMonth, ", "))
		}
	}

	if s.Frequency == FrequencyDate {
		if _, err := time.Parse(dateLayout, s.Date); err != nil {
			add("date", "must be a date such as 2027-01-31 with frequency date")
		}
	} else if s.Date != "" {
		add("date", "applies to frequency date only")
	}

	if _, ok := DateRepeats[s.DateRepeat]; !ok {
		add("date_repeat", "must be one of %s", strings.Join(DateRepeatNames, ", "))
	} else if s.DateRepeat != "none" && s.Frequency != FrequencyDate {
		add("date_repeat", "applies to frequency date only; leave it none")
	}

	if s.Hour < 0 || s.Hour > 23 {
		add("hour", "must be 0 to 23")
	}

	if s.Minute < 0 || s.Minute > 59 {
		add("minute", "must be 0 to 59")
	}

	switch {
	case s.RepeatMinutes != 0 && s.RepeatHours != 0:
		add("repeat_every_hours", "conflicts with repeat_every_minutes; set one")
	case s.RepeatMinutes != 0:
		if !slices.Contains(RepeatMinutes, s.RepeatMinutes) {
			add("repeat_every_minutes", "must be one of 1, 5, 10, 15, 20 or 30")
		}

		if s.Minute != 0 {
			add("minute", "must be 0 with repeat_every_minutes: the repeats start on the hour")
		}

		if s.RepeatUntilHour < s.Hour || s.RepeatUntilHour > 23 {
			add("repeat_until_hour", "must be from hour (%d) to 23", s.Hour)
		}
	case s.RepeatHours != 0:
		if s.RepeatHours < 1 || s.Hour+s.RepeatHours > 23 {
			add("repeat_every_hours", "must be from 1 to %d, so that a repeat falls on the same day", 23-s.Hour)
		} else if s.RepeatUntilHour < s.Hour || s.RepeatUntilHour > 23 || (s.RepeatUntilHour-s.Hour)%s.RepeatHours != 0 {
			add("repeat_until_hour", "must be one of the repeat hours: hour (%d) plus a multiple of %d, up to 23", s.Hour, s.RepeatHours)
		}
	case s.RepeatUntilHour != s.Hour && s.RepeatUntilHour != 0:
		add("repeat_until_hour", "applies with repeat_every_minutes or repeat_every_hours only")
	}

	return out
}

// Encode returns the schedule object create and set send, with the keys DSM's
// UI sends: week_day only on days of the week, date only on a date.
func (s Schedule) Encode() (map[string]any, error) {
	if problems := s.Validate(); len(problems) > 0 {
		return nil, fmt.Errorf("schedule %s %s", problems[0].Attribute, problems[0].Message)
	}

	out := map[string]any{
		"hour":                     s.Hour,
		"minute":                   s.Minute,
		"repeat_min":               s.RepeatMinutes,
		"repeat_hour":              s.RepeatHours,
		"last_work_hour":           s.Hour,
		"monthly_week":             []string{},
		"repeat_min_store_config":  RepeatMinutes,
		"repeat_hour_store_config": repeatHourChoices(),
	}

	if s.RepeatMinutes != 0 || s.RepeatHours != 0 {
		out["last_work_hour"] = s.RepeatUntilHour
	}

	switch s.Frequency {
	case FrequencyDate:
		d, _ := time.Parse(dateLayout, s.Date)
		out["date_type"] = 1
		out["date"] = fmt.Sprintf("%d/%d/%d", d.Year(), int(d.Month()), d.Day())
		out["repeat_date"] = DateRepeats[s.DateRepeat]
	default:
		out["date_type"] = 0

		days := s.DaysOfWeek
		if s.Frequency == FrequencyDaily {
			days = Weekdays
		}

		out["week_day"] = encodeWeekdays(days)

		switch s.Frequency {
		case FrequencyDaily:
			out["repeat_date"] = weekdayDaily
		case FrequencyWeekly:
			out["repeat_date"] = weekdayWeekly
		case FrequencyMonthly:
			out["repeat_date"] = weekdayMonth

			weeks := make([]string, 0, len(s.WeeksOfMonth))
			for _, w := range WeeksOfMonth {
				if slices.Contains(s.WeeksOfMonth, w) {
					weeks = append(weeks, w)
				}
			}

			out["monthly_week"] = weeks
		}
	}

	return out, nil
}

func repeatHourChoices() []int64 {
	out := make([]int64, 0, 23)
	for h := int64(1); h <= 23; h++ {
		out = append(out, h)
	}

	return out
}

// encodeWeekdays returns DSM's week_day: digits in ascending order, 0 for
// Sunday, joined by commas.
func encodeWeekdays(days []string) string {
	var digits []string

	for i, d := range Weekdays {
		if slices.Contains(days, d) {
			digits = append(digits, strconv.Itoa(i))
		}
	}

	return strings.Join(digits, ",")
}

// ScheduleError is a schedule DSM holds in a shape the provider does not
// manage, such as one written by another tool.
type ScheduleError struct {
	What string
}

func (e *ScheduleError) Error() string {
	return "the task's schedule is not one the provider manages: " + e.What
}

// SafeError marks the message as free of secrets: it holds numbers only.
func (e *ScheduleError) SafeError() {}

// DecodeSchedule reads a schedule object of get v4. A shape the provider has
// no form for, such as an unknown date_type or repeat_date, is an error naming
// the values, never a guess. On a date DSM keeps a week_day of every day,
// which is ignored; on days of the week it keeps a date, also ignored.
func DecodeSchedule(o dsm.Object) (Schedule, error) {
	num := func(key string) (int64, error) {
		v := o.Int(key)
		if v == nil {
			return 0, &ScheduleError{What: "it has no " + key}
		}

		return *v, nil
	}

	var s Schedule

	dateType, err := num("date_type")
	if err != nil {
		return s, err
	}

	repeatDate, err := num("repeat_date")
	if err != nil {
		return s, err
	}

	for key, dst := range map[string]*int64{"hour": &s.Hour, "minute": &s.Minute, "repeat_min": &s.RepeatMinutes, "repeat_hour": &s.RepeatHours} {
		if *dst, err = num(key); err != nil {
			return s, err
		}
	}

	last, err := num("last_work_hour")
	if err != nil {
		return s, err
	}

	// DSM stores numbers its UI never offers, such as hour 24, a 7-minute
	// repeat or both repeats; they are read as they are, so the plan shows
	// them as a change and validation refuses to write them.
	if s.RepeatMinutes != 0 || s.RepeatHours != 0 {
		s.RepeatUntilHour = last
	}

	s.DateRepeat = "none"

	switch dateType {
	case 0:
		days, err := decodeWeekdays(o.String("week_day"))
		if err != nil {
			return s, err
		}

		switch repeatDate {
		case weekdayDaily:
			if len(days) != len(Weekdays) {
				return s, &ScheduleError{What: "it runs daily on some days of the week only"}
			}

			s.Frequency = FrequencyDaily
		case weekdayWeekly:
			s.Frequency, s.DaysOfWeek = FrequencyWeekly, days
		case weekdayMonth:
			s.Frequency, s.DaysOfWeek = FrequencyMonthly, days

			var weeks []string
			if raw, ok := o["monthly_week"]; ok {
				if err := json.Unmarshal(raw, &weeks); err != nil {
					return s, &ScheduleError{What: "its monthly_week is not a list of weeks"}
				}
			}

			for _, w := range weeks {
				if !slices.Contains(WeeksOfMonth, w) {
					return s, &ScheduleError{What: "it names an unknown week of the month"}
				}
			}

			s.WeeksOfMonth = weeks
		default:
			return s, &ScheduleError{What: fmt.Sprintf("repeat_date %d on days of the week", repeatDate)}
		}
	case 1:
		s.Frequency = FrequencyDate

		name := ""
		for n, code := range DateRepeats {
			if code == repeatDate {
				name = n
			}
		}

		if name == "" {
			return s, &ScheduleError{What: fmt.Sprintf("repeat_date %d on a date", repeatDate)}
		}

		s.DateRepeat = name

		raw := o.String("date")
		if raw == nil {
			return s, &ScheduleError{What: "it has no date"}
		}

		d, err := time.Parse("2006/1/2", *raw)
		if err != nil {
			return s, &ScheduleError{What: "its date is not year/month/day"}
		}

		s.Date = d.Format(dateLayout)
	default:
		return s, &ScheduleError{What: fmt.Sprintf("date_type %d", dateType)}
	}

	return s, nil
}

func decodeWeekdays(raw *string) ([]string, error) {
	if raw == nil {
		return nil, &ScheduleError{What: "it has no week_day"}
	}

	var days []string

	if *raw == "" {
		return days, nil
	}

	for _, part := range strings.Split(*raw, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 0 || n >= len(Weekdays) {
			return nil, &ScheduleError{What: "its week_day is not a list of day numbers"}
		}

		if !slices.Contains(days, Weekdays[n]) {
			days = append(days, Weekdays[n])
		}
	}

	return days, nil
}

// Equal reports whether s and o describe the same schedule: days and weeks
// compare as sets.
func (s Schedule) Equal(o Schedule) bool {
	a, b := s.normalized(), o.normalized()

	return a.Frequency == b.Frequency && slices.Equal(a.DaysOfWeek, b.DaysOfWeek) && slices.Equal(a.WeeksOfMonth, b.WeeksOfMonth) &&
		a.Date == b.Date && a.DateRepeat == b.DateRepeat && a.Hour == b.Hour && a.Minute == b.Minute &&
		a.RepeatMinutes == b.RepeatMinutes && a.RepeatHours == b.RepeatHours && a.RepeatUntilHour == b.RepeatUntilHour
}

// normalized orders days and weeks as DSM does and drops duplicates.
func (s Schedule) normalized() Schedule {
	s.DaysOfWeek = ordered(Weekdays, s.DaysOfWeek)
	s.WeeksOfMonth = ordered(WeeksOfMonth, s.WeeksOfMonth)

	return s
}

func ordered(order, values []string) []string {
	var out []string

	for _, v := range order {
		if slices.Contains(values, v) {
			out = append(out, v)
		}
	}

	return out
}

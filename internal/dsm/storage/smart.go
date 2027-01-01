package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// What a test task tests, how thoroughly and on which drives, as DSM spells
// them.
const (
	// SmartTestTypeSmart is the test_type of a S.M.A.R.T. test. DSM's other
	// types are the IronWolf Health test ("adv") and both ("all").
	SmartTestTypeSmart = "smart"

	// SmartTestStyleQuick and SmartTestStyleExtended are the test_style of a
	// quick and of an extended test.
	SmartTestStyleQuick    = "quick"
	SmartTestStyleExtended = "extend"

	// SmartTestRangeAll is the test_range of a task that tests every drive
	// supporting the test. DSM's other range, "sel", names drives.
	SmartTestRangeAll = "all"
)

// Frequencies of a test schedule, the two Storage Manager offers: on days of
// the week, or on a date that may repeat.
const (
	SmartTestWeekly = "weekly"
	SmartTestDate   = "date"
)

// SmartTestFrequencies lists every frequency.
var SmartTestFrequencies = []string{SmartTestWeekly, SmartTestDate}

// SmartTestDateRepeats are how a schedule on a date repeats, with DSM's codes.
var SmartTestDateRepeats = map[string]int64{"none": 0, "monthly": 1, "every_3_months": 5, "every_6_months": 3, "yearly": 2}

// SmartTestDateRepeatNames lists SmartTestDateRepeats in Storage Manager's
// order.
var SmartTestDateRepeatNames = []string{"none", "monthly", "every_3_months", "every_6_months", "yearly"}

const (
	smartTestDateLayout = "2006-01-02"
	// smartTestNew is the id Storage Manager sends, as text, for a task DSM
	// is to create, and reads the values of a new task under.
	smartTestNew = -1
)

// SmartTestSchedule is when a test task runs.
type SmartTestSchedule struct {
	// Frequency is SmartTestWeekly or SmartTestDate.
	Frequency string
	// DaysOfWeek are weekday names (weekly); all seven run the task daily.
	DaysOfWeek []string
	// Date is the first run's date, YYYY-MM-DD (date).
	Date string
	// DateRepeat is how a date schedule repeats; "none" otherwise.
	DateRepeat string
	Hour       int64
	Minute     int64
	// RepeatHours repeats the task on its days every so many hours, from
	// Hour until RepeatUntilHour; zero means no repeat.
	RepeatHours     int64
	RepeatUntilHour int64
}

// SmartTestProblem is a schedule value the provider refuses, with the
// attribute it concerns.
type SmartTestProblem struct {
	Attribute string
	Message   string
}

// Validate returns every problem with s; none means Encode will accept it.
func (s SmartTestSchedule) Validate() []SmartTestProblem {
	var out []SmartTestProblem

	add := func(attr, format string, args ...any) {
		out = append(out, SmartTestProblem{Attribute: attr, Message: fmt.Sprintf(format, args...)})
	}

	if !slices.Contains(SmartTestFrequencies, s.Frequency) {
		add("frequency", "must be one of %s", strings.Join(SmartTestFrequencies, ", "))
		return out
	}

	switch {
	case s.Frequency == SmartTestWeekly && len(s.DaysOfWeek) == 0:
		add("days_of_week", "is required with frequency weekly")
	case s.Frequency != SmartTestWeekly && len(s.DaysOfWeek) > 0:
		add("days_of_week", "applies to frequency weekly only")
	}

	for _, d := range s.DaysOfWeek {
		if !slices.Contains(Days, d) {
			add("days_of_week", "%q is not a day of the week; use %s", d, strings.Join(Days, ", "))
		}
	}

	if s.Frequency == SmartTestDate {
		if _, err := time.Parse(smartTestDateLayout, s.Date); err != nil {
			add("date", "must be a date such as 2027-01-31 with frequency date")
		}
	} else if s.Date != "" {
		add("date", "applies to frequency date only")
	}

	if _, ok := SmartTestDateRepeats[s.DateRepeat]; !ok {
		add("date_repeat", "must be one of %s", strings.Join(SmartTestDateRepeatNames, ", "))
	} else if s.DateRepeat != "none" && s.Frequency != SmartTestDate {
		add("date_repeat", "applies to frequency date only; leave it none")
	}

	for _, n := range []struct {
		attr       string
		value, max int64
	}{
		{"hour", s.Hour, 23},
		{"minute", s.Minute, 59},
		{"repeat_every_hours", s.RepeatHours, 23},
		{"repeat_until_hour", s.RepeatUntilHour, 23},
	} {
		if n.value < 0 || n.value > n.max {
			add(n.attr, "must be between 0 and %d", n.max)
		}
	}

	switch {
	case s.RepeatHours == 0 && s.RepeatUntilHour != 0 && s.RepeatUntilHour != s.Hour:
		add("repeat_until_hour", "applies with repeat_every_hours only")
	case s.RepeatHours != 0 && s.RepeatUntilHour < s.Hour:
		add("repeat_until_hour", "must not be before hour %d", s.Hour)
	}

	return out
}

// SmartTestKept is what DSM holds of a task beyond what the provider manages.
// A write sends it back unchanged, as Storage Manager's form does: the owner,
// the range of IronWolf tests, and the half of the schedule its frequency does
// not use, which is the date and repeat of a weekly schedule and the days of
// one on a date. A field DSM did not return is empty, and left out of the
// write.
type SmartTestKept struct {
	Owner    string
	AdvRange string
	// Date is DSM's date, as year/month/day.
	Date string
	// Days is DSM's week_name: day numbers joined by commas.
	Days   string
	Repeat *int64
}

// Encode returns the schedule object set sends, with the keys Storage
// Manager's form sends. kept fills the half the frequency does not use.
func (s SmartTestSchedule) Encode(kept SmartTestKept) (map[string]any, error) {
	if problems := s.Validate(); len(problems) > 0 {
		return nil, fmt.Errorf("schedule %s %s", problems[0].Attribute, problems[0].Message)
	}

	out := map[string]any{
		"hour":           s.Hour,
		"min":            s.Minute,
		"repeat_hour":    s.RepeatHours,
		"repeat_min":     0,
		"last_work_hour": s.Hour,
	}

	if s.RepeatHours != 0 {
		out["last_work_hour"] = s.RepeatUntilHour
	}

	if s.Frequency == SmartTestDate {
		d, _ := time.Parse(smartTestDateLayout, s.Date)
		out["date_type"] = 1
		out["date"] = fmt.Sprintf("%d/%d/%d", d.Year(), int(d.Month()), d.Day())
		out["repeat"] = SmartTestDateRepeats[s.DateRepeat]

		if kept.Days != "" {
			out["week_name"] = kept.Days
		}

		return out, nil
	}

	var days []int64

	for i, d := range Days {
		if slices.Contains(s.DaysOfWeek, d) {
			days = append(days, int64(i))
		}
	}

	out["date_type"] = 0
	out["week_name"] = dsm.FormatDays(days)

	if kept.Date != "" {
		out["date"] = kept.Date
	}

	if kept.Repeat != nil {
		out["repeat"] = *kept.Repeat
	}

	return out, nil
}

// SmartTestScheduleError is a schedule DSM holds in a shape the provider does
// not manage, such as one written by another tool.
type SmartTestScheduleError struct {
	What string
}

func (e *SmartTestScheduleError) Error() string {
	return "the test task's schedule is not one the provider manages: " + e.What
}

// SafeError marks the message as free of secrets: it holds numbers only.
func (e *SmartTestScheduleError) SafeError() {}

// DecodeSmartTestSchedule reads a schedule object of get. A shape the provider
// has no form for is an error naming the values, never a guess. On days of the
// week DSM keeps a date and a repeat, which are ignored; on a date it keeps
// days, also ignored.
func DecodeSmartTestSchedule(o dsm.Object) (SmartTestSchedule, error) {
	num := func(key string) (int64, error) {
		v := o.Int(key)
		if v == nil {
			return 0, &SmartTestScheduleError{What: "it has no " + key}
		}

		return *v, nil
	}

	var (
		s                         SmartTestSchedule
		dateType, repeatMin, last int64
		err                       error
	)

	for key, dst := range map[string]*int64{
		"date_type": &dateType, "hour": &s.Hour, "min": &s.Minute, "repeat_hour": &s.RepeatHours, "repeat_min": &repeatMin, "last_work_hour": &last,
	} {
		if *dst, err = num(key); err != nil {
			return s, err
		}
	}

	if repeatMin != 0 {
		return s, &SmartTestScheduleError{What: fmt.Sprintf("it repeats every %d minutes", repeatMin)}
	}

	if s.RepeatHours != 0 {
		s.RepeatUntilHour = last
	}

	s.DateRepeat = "none"

	switch dateType {
	case 0:
		raw := o.String("week_name")
		if raw == nil {
			return s, &SmartTestScheduleError{What: "it has no week_name"}
		}

		days, ok := dsm.ParseDays(*raw)
		if !ok {
			return s, &SmartTestScheduleError{What: "its week_name is not a list of day numbers"}
		}

		if len(days) == 0 {
			return s, &SmartTestScheduleError{What: "it runs on no day of the week"}
		}

		s.Frequency = SmartTestWeekly

		for _, d := range days {
			s.DaysOfWeek = append(s.DaysOfWeek, Days[d])
		}
	case 1:
		repeat, err := num("repeat")
		if err != nil {
			return s, err
		}

		name := ""

		for n, code := range SmartTestDateRepeats {
			if code == repeat {
				name = n
			}
		}

		if name == "" {
			return s, &SmartTestScheduleError{What: fmt.Sprintf("repeat %d on a date", repeat)}
		}

		raw := o.String("date")
		if raw == nil {
			return s, &SmartTestScheduleError{What: "it has no date"}
		}

		d, err := time.Parse("2006/1/2", *raw)
		if err != nil {
			return s, &SmartTestScheduleError{What: "its date is not year/month/day"}
		}

		s.Frequency, s.DateRepeat, s.Date = SmartTestDate, name, d.Format(smartTestDateLayout)
	default:
		return s, &SmartTestScheduleError{What: fmt.Sprintf("date_type %d", dateType)}
	}

	return s, nil
}

// Equal reports whether s and o describe the same schedule: days compare as
// a set.
func (s SmartTestSchedule) Equal(o SmartTestSchedule) bool {
	return s.Frequency == o.Frequency && slices.Equal(orderedDays(s.DaysOfWeek), orderedDays(o.DaysOfWeek)) &&
		s.Date == o.Date && s.DateRepeat == o.DateRepeat && s.Hour == o.Hour && s.Minute == o.Minute &&
		s.RepeatHours == o.RepeatHours && s.RepeatUntilHour == o.RepeatUntilHour
}

// orderedDays orders days as DSM does and drops duplicates.
func orderedDays(days []string) []string {
	var out []string

	for _, d := range Days {
		if slices.Contains(days, d) {
			out = append(out, d)
		}
	}

	return out
}

// SmartTestListed is one task of the test scheduler's list.
type SmartTestListed struct {
	ID              int64
	Name            string
	Enabled         *bool
	NextTriggerTime *string
}

// SmartTests returns every task of the test scheduler, S.M.A.R.T. and
// IronWolf, sorted by name and id. Every task is registered with the write
// guard under its name.
func SmartTests(ctx context.Context, c *client.Client) ([]SmartTestListed, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodSmartTestList, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodSmartTestList, data, "items")
	if err != nil {
		return nil, err
	}

	tasks := make([]SmartTestListed, 0, len(items))

	for _, o := range items {
		id, name := o.Int("id"), o.String("task_name")
		if id == nil || name == nil {
			return nil, &client.UnexpectedReplyError{API: MethodSmartTestList.API, Method: MethodSmartTestList.Name, What: "a task lacks its id or task_name"}
		}

		c.SeeID(smartSchedulerAPI, strconv.FormatInt(*id, 10), *name)

		tasks = append(tasks, SmartTestListed{ID: *id, Name: *name, Enabled: o.Bool("enabled"), NextTriggerTime: o.String("next_trigger_time")})
	}

	slices.SortFunc(tasks, func(a, b SmartTestListed) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}

		return int(a.ID - b.ID)
	})

	return tasks, nil
}

// FindSmartTest returns the test task with id, or found=false when the
// complete list does not contain it.
func FindSmartTest(ctx context.Context, c *client.Client, id int64) (SmartTestListed, bool, error) {
	tasks, err := SmartTests(ctx, c)
	if err != nil {
		return SmartTestListed{}, false, err
	}

	for _, t := range tasks {
		if t.ID == id {
			return t, true, nil
		}
	}

	return SmartTestListed{}, false, nil
}

// SmartTestsNamed returns every test task named exactly name.
func SmartTestsNamed(ctx context.Context, c *client.Client, name string) ([]SmartTestListed, error) {
	tasks, err := SmartTests(ctx, c)
	if err != nil {
		return nil, err
	}

	var out []SmartTestListed

	for _, t := range tasks {
		if t.Name == name {
			out = append(out, t)
		}
	}

	return out, nil
}

// SmartTest is one test task as get answers it.
type SmartTest struct {
	ID      int64
	Name    string
	Enabled bool
	// TestType is SmartTestTypeSmart for a S.M.A.R.T. test.
	TestType string
	// Style is SmartTestStyleQuick or SmartTestStyleExtended.
	Style string
	// Range is SmartTestRangeAll for a test of every supported drive.
	Range string
	// Schedule is nil when the task's schedule fits none of the shapes the
	// provider manages; ScheduleErr says why.
	Schedule    *SmartTestSchedule
	ScheduleErr error
	Kept        SmartTestKept
}

// smartTestParts reads the three objects get answers for id.
func smartTestParts(ctx context.Context, c *client.Client, id int64) (basic, app, schedule dsm.Object, err error) {
	var data struct {
		Task []struct {
			Basic    dsm.Object `json:"basic"`
			App      dsm.Object `json:"app"`
			Schedule dsm.Object `json:"schedule"`
		} `json:"task"`
	}

	if err := c.Call(ctx, MethodSmartTestGet, client.Params{"id": id}, &data); err != nil {
		return nil, nil, nil, err
	}

	if len(data.Task) != 1 || data.Task[0].Basic == nil || data.Task[0].App == nil || data.Task[0].Schedule == nil {
		return nil, nil, nil, &client.UnexpectedReplyError{
			API: MethodSmartTestGet.API, Method: MethodSmartTestGet.Name, What: "the reply is not one task with its basic, app and schedule objects",
		}
	}

	return data.Task[0].Basic, data.Task[0].App, data.Task[0].Schedule, nil
}

func smartTestKept(basic, app, schedule dsm.Object) SmartTestKept {
	return SmartTestKept{
		Owner:    dsm.Deref(basic.String("owner")),
		AdvRange: dsm.Deref(app.String("adv_test_range")),
		Date:     dsm.Deref(schedule.String("date")),
		Days:     dsm.Deref(schedule.String("week_name")),
		Repeat:   schedule.Int("repeat"),
	}
}

// GetSmartTest reads the task id. DSM answers CodeSmartTestFailed for an id
// it does not have, so a caller finds the task in the list first.
func GetSmartTest(ctx context.Context, c *client.Client, id int64) (SmartTest, error) {
	basic, app, schedule, err := smartTestParts(ctx, c, id)
	if err != nil {
		return SmartTest{}, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodSmartTestGet.API, Method: MethodSmartTestGet.Name, What: what}
	}

	gotID, name, enabled := basic.Int("id"), basic.String("task_name"), basic.String("enabled")
	if gotID == nil || *gotID != id || name == nil || enabled == nil {
		return SmartTest{}, unexpected("the reply is not the task asked for, with its task_name and enabled")
	}

	testType, style, testRange := app.String("test_type"), app.String("test_style"), app.String("test_range")
	if testType == nil || style == nil || testRange == nil {
		return SmartTest{}, unexpected("the task lacks its test_type, test_style or test_range")
	}

	c.SeeID(smartSchedulerAPI, strconv.FormatInt(id, 10), *name)

	t := SmartTest{
		ID:   id,
		Name: *name,
		// Storage Manager's form reads anything but "on" as off.
		Enabled:  *enabled == "on",
		TestType: *testType,
		Style:    *style,
		Range:    *testRange,
		Kept:     smartTestKept(basic, app, schedule),
	}

	s, err := DecodeSmartTestSchedule(schedule)
	if err != nil {
		t.ScheduleErr = err
	} else {
		t.Schedule = &s
	}

	return t, nil
}

// SmartTestDefaults reads the values DSM gives a new task, which Storage
// Manager's form starts from and a create sends back where the provider
// manages none.
func SmartTestDefaults(ctx context.Context, c *client.Client) (SmartTestKept, error) {
	basic, app, schedule, err := smartTestParts(ctx, c, smartTestNew)
	if err != nil {
		return SmartTestKept{}, err
	}

	return smartTestKept(basic, app, schedule), nil
}

// SmartTestSpec is a S.M.A.R.T. test of every supported drive as the provider
// writes it.
type SmartTestSpec struct {
	Name    string
	Enabled bool
	// Style is SmartTestStyleQuick or SmartTestStyleExtended.
	Style    string
	Schedule SmartTestSchedule
}

// params builds what set sends for the task id, "-1" for a new one: the task
// twice, as basic and as app, and its schedule.
func (s SmartTestSpec) params(m client.Method, id int64, kept SmartTestKept) (client.Params, error) {
	refused := func(what string) error {
		return &client.RequestError{API: m.API, Method: m.Name, What: what}
	}

	if s.Style != SmartTestStyleQuick && s.Style != SmartTestStyleExtended {
		return nil, refused("the test style is neither quick nor extended")
	}

	schedule, err := s.Schedule.Encode(kept)
	if err != nil {
		return nil, refused(err.Error())
	}

	task := map[string]any{
		"id":         strconv.FormatInt(id, 10),
		"test_type":  SmartTestTypeSmart,
		"task_name":  s.Name,
		"enabled":    strconv.FormatBool(s.Enabled),
		"test_style": s.Style,
		"test_range": SmartTestRangeAll,
	}

	if kept.Owner != "" {
		task["owner"] = kept.Owner
	}

	if kept.AdvRange != "" {
		task["adv_test_range"] = kept.AdvRange
	}

	return client.Params{"basic": task, "app": task, "schedule": schedule}, nil
}

// CreateSmartTest creates a test task from DSM's values of a new one, as
// Storage Manager's form does. DSM's answer names no task: the caller finds it
// in the list, by its name, which DSM keeps unique among test tasks. A failure
// to read those values is a create that was never sent.
func CreateSmartTest(ctx context.Context, c *client.Client, spec SmartTestSpec) error {
	m := MethodSmartTestCreate

	kept, err := SmartTestDefaults(ctx, c)
	if err != nil {
		return &client.NotSentError{API: m.API, Method: m.Name, Err: err}
	}

	p, err := spec.params(m, smartTestNew, kept)
	if err != nil {
		return err
	}

	return c.Call(ctx, m, p, nil)
}

// SetSmartTest writes the whole task current, which the caller read from DSM,
// as spec describes it: DSM renames it in place and turns it on or off.
func SetSmartTest(ctx context.Context, c *client.Client, current SmartTest, spec SmartTestSpec) error {
	p, err := spec.params(MethodSmartTestSet, current.ID, current.Kept)
	if err != nil {
		return err
	}

	return c.Call(ctx, MethodSmartTestSet, p, nil)
}

// DeleteSmartTest deletes the task id. DSM answers CodeSmartTestFailed for an
// id it does not have.
func DeleteSmartTest(ctx context.Context, c *client.Client, id int64) error {
	return c.Call(ctx, MethodSmartTestDelete, client.Params{"tasks": []int64{id}}, nil)
}

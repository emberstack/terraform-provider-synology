package security

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The Security Advisor baselines: the check lists a scan runs.
var Baselines = []string{"home", "company", "custom"}

// Advisor is Security Advisor's settings, from SecurityScan.Conf and
// SecurityAdvisor.Conf. A field DSM did not return is nil.
type Advisor struct {
	Baseline        *string
	ScheduleEnabled *bool
	// Weekdays are the days the scheduled scan runs, 0 for Sunday to 6.
	Weekdays []int64
	Hour     *int64
	Minute   *int64
	// TaskID is the Task Scheduler task DSM keeps the schedule in; every
	// schedule write carries it.
	TaskID         *int64
	DailyReport    *bool
	MonthlyReport  *bool
	ReportLocation *string
}

// GetAdvisor reads Security Advisor's settings.
func GetAdvisor(ctx context.Context, c *client.Client) (Advisor, error) {
	var scan, conf dsm.Object

	if err := c.Call(ctx, MethodScanConfGet, client.Params{}, &scan); err != nil {
		return Advisor{}, err
	}

	if err := c.Call(ctx, MethodAdvisorConfGet, client.Params{}, &conf); err != nil {
		return Advisor{}, err
	}

	a := Advisor{
		Baseline:        scan.String("defaultGroup"),
		ScheduleEnabled: scan.Bool("enableSchedule"),
		Hour:            scan.Int("hour"),
		Minute:          scan.Int("minute"),
		TaskID:          scan.Int("scheduleTaskId"),
		DailyReport:     conf.Bool("enable_daily_report"),
		MonthlyReport:   conf.Bool("enable_monthly_report"),
		ReportLocation:  conf.String("location"),
	}

	if days := scan.String("weekday"); days != nil {
		parsed, ok := ParseWeekdays(*days)
		if !ok {
			return Advisor{}, &client.UnexpectedReplyError{API: MethodScanConfGet.API, Method: MethodScanConfGet.Name, What: "the reply's weekday is not a list of days 0 to 6"}
		}

		a.Weekdays = parsed
	}

	return a, nil
}

// ParseWeekdays reads DSM's weekday text, days 0 to 6 joined with commas,
// sorted and without repeats.
func ParseWeekdays(s string) ([]int64, bool) {
	out := []int64{}

	if strings.TrimSpace(s) == "" {
		return out, true
	}

	for _, part := range strings.Split(s, ",") {
		n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || n < 0 || n > 6 {
			return nil, false
		}

		out = append(out, n)
	}

	slices.Sort(out)

	return slices.Compact(out), true
}

// FormatWeekdays writes days as DSM's weekday text.
func FormatWeekdays(days []int64) string {
	sorted := slices.Clone(days)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	parts := make([]string, 0, len(sorted))
	for _, d := range sorted {
		parts = append(parts, strconv.FormatInt(d, 10))
	}

	return strings.Join(parts, ",")
}

// Schedule is a write of the scan schedule: every field is sent, with the
// task id get answered.
type Schedule struct {
	Enabled  bool
	Weekdays []int64
	Hour     int64
	Minute   int64
	TaskID   int64
}

// SetScan writes the scan settings: the baseline when not nil, the schedule
// when not nil.
func SetScan(ctx context.Context, c *client.Client, baseline *string, schedule *Schedule) error {
	input := map[string]any{}

	if baseline != nil {
		input["argGroup"] = *baseline
	}

	if schedule != nil {
		input["enableSchedule"] = schedule.Enabled
		input["weekday"] = FormatWeekdays(schedule.Weekdays)
		input["hour"] = schedule.Hour
		input["minute"] = schedule.Minute
		input["scheduleTaskId"] = schedule.TaskID
	}

	return c.Call(ctx, MethodScanConfSet, client.Params{"Input": input}, nil)
}

// AdvisorConf is a write of SecurityAdvisor.Conf; nil fields are left out.
type AdvisorConf struct {
	Baseline       *string
	DailyReport    *bool
	MonthlyReport  *bool
	ReportLocation *string
}

// SetAdvisorConf writes w.
func SetAdvisorConf(ctx context.Context, c *client.Client, w AdvisorConf) error {
	p := client.Params{}

	if w.Baseline != nil {
		p["group"] = *w.Baseline
	}

	if w.DailyReport != nil {
		p["enable_daily_report"] = *w.DailyReport
	}

	if w.MonthlyReport != nil {
		p["enable_monthly_report"] = *w.MonthlyReport
	}

	if w.ReportLocation != nil {
		p["location"] = *w.ReportLocation
	}

	return c.Call(ctx, MethodAdvisorConfSet, p, nil)
}

// CheckItem is one item of a baseline's check list. Config holds a real-time
// alert's thresholds, such as thresh_fails and thresh_minutes; items without
// thresholds have none.
type CheckItem struct {
	Analyzer string
	Label    string
	Enabled  *bool
	Severity *string
	Category *string
	Config   map[string]int64
}

// Checklist returns the check list of baseline. An item DSM lists twice is
// returned once.
func Checklist(ctx context.Context, c *client.Client, baseline string) ([]CheckItem, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodChecklistList, client.Params{"group": baseline}, &data); err != nil {
		return nil, err
	}

	var top dsm.Object
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, &client.UnexpectedReplyError{API: MethodChecklistList.API, Method: MethodChecklistList.Name, What: "the reply is not an object"}
	}

	items, err := dsm.DecodeArray(MethodChecklistList, top["items"])
	if err != nil {
		return nil, err
	}

	out := make([]CheckItem, 0, len(items))
	seen := map[string]bool{}

	for _, o := range items {
		analyzer, label := o.String("analyzer"), o.String("label")
		if analyzer == nil || label == nil || *analyzer == "" || *label == "" {
			return nil, &client.UnexpectedReplyError{API: MethodChecklistList.API, Method: MethodChecklistList.Name, What: "an item lacks its analyzer or label"}
		}

		key := *analyzer + "/" + *label
		if seen[key] {
			continue
		}

		seen[key] = true

		item := CheckItem{Analyzer: *analyzer, Label: *label, Enabled: o.Bool("enable"), Severity: o.String("severity"), Category: o.String("category")}

		var config dsm.Object
		if raw, ok := o["config"]; ok && json.Unmarshal(raw, &config) == nil && config != nil {
			item.Config = map[string]int64{}

			for k := range config {
				if n := config.Int(k); n != nil {
					item.Config[k] = *n
				}
			}
		}

		out = append(out, item)
	}

	return out, nil
}

// SetAlert writes the thresholds of the real-time check analyzer/label; the
// Control Panel sends every threshold the check has.
func SetAlert(ctx context.Context, c *client.Client, analyzer, label string, config map[string]int64) error {
	return c.Call(ctx, MethodAlertSet, client.Params{"analyzer": analyzer, "label": label, "config": config}, nil)
}

package upgrade

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The update policies DSM's Update Settings dialog offers, as DSM names them
// in autoupdate_type.
const (
	// AutoUpdateImportant is "Automatically install important updates".
	AutoUpdateImportant = "hotfix-security"
	// AutoUpdateLatest is "Automatically install the latest updates".
	AutoUpdateLatest = "hotfix"
	// AutoUpdateNotify is "Notify me and let me decide whether to install the
	// update".
	AutoUpdateNotify = "notify"
)

// Settings are DSM's update settings. A nil field is one DSM did not return.
type Settings struct {
	// AutoUpdate is the update policy, autoupdate_type: AutoUpdateImportant,
	// AutoUpdateLatest, AutoUpdateNotify, or whatever else DSM reports.
	AutoUpdate *string
	// Schedule is when DSM installs updates under an automatic policy.
	Schedule *Schedule
}

// Schedule is the weekly update schedule, in DSM's time zone.
type Schedule struct {
	// Days are the days of the week, 0 (Sunday) to 6 (Saturday), sorted and
	// without repeats.
	Days []int64
	// Hour is 0 to 23, Minute 0 to 59.
	Hour, Minute int64
}

// GetSettings reads the update settings.
func GetSettings(ctx context.Context, c *client.Client) (Settings, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodSettingGet, client.Params{}, &o); err != nil {
		return Settings{}, err
	}

	s := Settings{AutoUpdate: o.String("autoupdate_type")}

	raw, ok := o["schedule"]
	if !ok || string(raw) == "null" {
		return s, nil
	}

	unexpected := &client.UnexpectedReplyError{API: apiSetting, Method: MethodSettingGet.Name, What: "the reply's schedule is not days 0 to 6 with an hour and a minute"}

	var sched dsm.Object
	if err := json.Unmarshal(raw, &sched); err != nil {
		return Settings{}, unexpected
	}

	hour, minute, week := sched.Int("hour"), sched.Int("minute"), sched.String("week_day")
	if hour == nil || minute == nil || week == nil {
		return Settings{}, unexpected
	}

	days, ok := dsm.ParseDays(*week)
	if !ok {
		return Settings{}, unexpected
	}

	s.Schedule = &Schedule{Days: days, Hour: *hour, Minute: *minute}

	return s, nil
}

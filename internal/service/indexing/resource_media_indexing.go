// Package indexing holds synology_media_indexing and
// synology_media_indexing_folders: Control Panel > Indexing Service.
package indexing

import (
	"context"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmindexing "github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewMediaIndexingFoldersResource,
		NewMediaIndexingResource,
	},
}

// The settings of the schedule, which DSM takes whole.
const (
	scheduleMode      = "schedule_mode"
	scheduleDays      = "schedule_days"
	scheduleStartHour = "schedule_start_hour"
	scheduleHours     = "schedule_hours"
)

// keptInAlways ends the description of a setting that matters only in
// schedule mode.
const keptInAlways = "DSM keeps it while `schedule_mode` is `always`; a change is then refused."

// NewMediaIndexingResource returns the synology_media_indexing resource.
func NewMediaIndexingResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "media_indexing",
		Group:       "media_indexing",
		Kind:        "Indexing Service settings",
		Description: "The Indexing Service's thumbnail quality and schedule (Control Panel > Indexing Service).",
		Settings: []settingsgroup.Setting{
			{Name: "thumbnail_quality", Kind: settingsgroup.String, Description: "The quality of the thumbnails DSM makes: `normal` or `high`."},
			{Name: scheduleMode, Kind: settingsgroup.String, Description: "`always` indexes whenever files change; `schedule` only within the hours below."},
			{Name: scheduleDays, Kind: settingsgroup.IntSet, Description: "In `schedule` mode, the days indexing runs: 0 (Sunday) to 6 (Saturday). " + keptInAlways},
			{Name: scheduleStartHour, Kind: settingsgroup.Int, Description: "In `schedule` mode, the hour indexing starts, 0-23. " + keptInAlways},
			{Name: scheduleHours, Kind: settingsgroup.Int, Description: "In `schedule` mode, how many hours indexing runs, 1-24. " + keptInAlways},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			q, err := dsmindexing.GetThumbnailQuality(ctx, c)
			if err != nil {
				return nil, err
			}

			s, err := dsmindexing.GetSchedule(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.StringValue(v, "thumbnail_quality", q)
			settingsgroup.StringValue(v, scheduleMode, s.Mode)
			settingsgroup.IntValue(v, scheduleStartHour, s.StartHour)
			settingsgroup.IntValue(v, scheduleHours, s.Duration)

			if s.Days != nil {
				v[scheduleDays] = s.Days
			}

			return v, nil
		},
		Preflight: checkSchedule,
		Send:      sendMediaIndexing,
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			// DSM stores any quality, one it does not know included; it turns a
			// mode it does not know into always, and refuses 0 or 25 hours.
			kit.CheckOneOf(diags, path.Root("thumbnail_quality"), settingsgroup.StringOf(want, "thumbnail_quality"), "normal", "high")
			kit.CheckOneOf(diags, path.Root(scheduleMode), settingsgroup.StringOf(want, scheduleMode), dsmindexing.ModeAlways, dsmindexing.ModeSchedule)
			kit.CheckBetween(diags, path.Root(scheduleStartHour), settingsgroup.IntOf(want, scheduleStartHour), 0, 23)
			kit.CheckBetween(diags, path.Root(scheduleHours), settingsgroup.IntOf(want, scheduleHours), 1, 24)

			if slices.ContainsFunc(settingsgroup.IntsOf(want, scheduleDays), func(d int64) bool { return d < 0 || d > 6 }) {
				diags.AddAttributeError(path.Root(scheduleDays), "Invalid day", "schedule_days holds days from 0 (Sunday) to 6 (Saturday).")
			}
		},
	})
}

// checkSchedule refuses a change of the schedule DSM would not store: in
// always mode the write carries the mode alone, and in schedule mode a
// setting DSM does not report cannot be sent back.
func checkSchedule(_ context.Context, _ *client.Client, current, changed settingsgroup.Values) error {
	if !scheduleChanged(changed) {
		return nil
	}

	schedule := scheduleOf(settingsgroup.Merged(current, changed))

	if schedule.Mode != nil && *schedule.Mode == dsmindexing.ModeAlways {
		for _, name := range []string{scheduleDays, scheduleStartHour, scheduleHours} {
			if _, ok := changed[name]; ok {
				return kit.Problemf("DSM indexes always, and the provider changes %s only in schedule mode: set schedule_mode = \"schedule\" with it, or leave it unset", name)
			}
		}

		return nil
	}

	if schedule.Mode == nil || schedule.Days == nil || schedule.StartHour == nil || schedule.Duration == nil {
		return kit.Problemf("DSM does not report its whole indexing schedule, and takes it only whole: configure " +
			"schedule_mode, schedule_days, schedule_start_hour and schedule_hours together")
	}

	return nil
}

func scheduleChanged(changed settingsgroup.Values) bool {
	return slices.ContainsFunc([]string{scheduleMode, scheduleDays, scheduleStartHour, scheduleHours}, func(name string) bool {
		_, ok := changed[name]
		return ok
	})
}

func scheduleOf(v settingsgroup.Values) dsmindexing.Schedule {
	return dsmindexing.Schedule{
		Mode: settingsgroup.StringOf(v, scheduleMode), Days: settingsgroup.IntsOf(v, scheduleDays),
		StartHour: settingsgroup.IntOf(v, scheduleStartHour), Duration: settingsgroup.IntOf(v, scheduleHours),
	}
}

func sendMediaIndexing(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
	if q := settingsgroup.StringOf(changed, "thumbnail_quality"); q != nil {
		if err := dsmindexing.SetThumbnailQuality(ctx, c, *q); err != nil {
			return err
		}
	}

	if !scheduleChanged(changed) {
		return nil
	}

	return dsmindexing.SetSchedule(ctx, c, scheduleOf(settingsgroup.Merged(current, changed)))
}

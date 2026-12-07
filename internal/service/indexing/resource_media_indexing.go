// Package indexing holds synology_media_indexing and
// synology_media_indexing_folders: Control Panel > Indexing Service.
package indexing

import (
	"context"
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

// scheduleOnly ends the description of a setting DSM keeps only in schedule
// mode.
const scheduleOnly = "Setting it while `schedule_mode` is, or stays, `always` is refused: DSM takes it only with schedule mode."

// scheduleSetting returns the first schedule setting want configures, or "".
func scheduleSetting(want settingsgroup.Values) string {
	for _, name := range []string{"schedule_days", "schedule_start_hour", "schedule_hours"} {
		if _, ok := want[name]; ok {
			return name
		}
	}

	return ""
}

// NewMediaIndexingResource returns the synology_media_indexing resource.
func NewMediaIndexingResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "media_indexing",
		Group:       "media_indexing",
		Kind:        "Indexing Service settings",
		Description: "The Indexing Service's thumbnail quality and schedule (Control Panel > Indexing Service).",
		Settings: []settingsgroup.Setting{
			{Name: "thumbnail_quality", Kind: settingsgroup.String, Description: "The quality of the thumbnails DSM makes: `normal` or `high`."},
			{Name: "schedule_mode", Kind: settingsgroup.String, Description: "`always` indexes whenever files change; `schedule` only within the hours below."},
			{Name: "schedule_days", Kind: settingsgroup.IntSet, Description: "In `schedule` mode, the days indexing runs: 0 (Sunday) to 6 (Saturday). " + scheduleOnly},
			{Name: "schedule_start_hour", Kind: settingsgroup.Int, Description: "In `schedule` mode, the hour indexing starts, 0-23. " + scheduleOnly},
			{Name: "schedule_hours", Kind: settingsgroup.Int, Description: "In `schedule` mode, how many hours indexing runs, 1-24. " + scheduleOnly},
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
			settingsgroup.StringValue(v, "schedule_mode", s.Mode)
			v["schedule_days"] = s.Days
			settingsgroup.IntValue(v, "schedule_start_hour", s.StartHour)
			settingsgroup.IntValue(v, "schedule_hours", s.Duration)

			return v, nil
		},
		// DSM takes the days and hours only with schedule mode: in always
		// mode the write carries the mode alone.
		Check: func(current, want settingsgroup.Values) error {
			mode := settingsgroup.StringOf(want, "schedule_mode")
			if mode == nil {
				mode = settingsgroup.StringOf(current, "schedule_mode")
			}

			if name := scheduleSetting(want); name != "" && mode != nil && *mode == dsmindexing.ModeAlways {
				return kit.Problemf("DSM indexes always, and takes %s only in schedule mode: set schedule_mode = \"schedule\" with it, or leave it unset", name)
			}

			return nil
		},
		Send: func(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
			if q := settingsgroup.StringOf(changed, "thumbnail_quality"); q != nil {
				if err := dsmindexing.SetThumbnailQuality(ctx, c, *q); err != nil {
					return err
				}
			}

			for _, name := range []string{"schedule_mode", "schedule_days", "schedule_start_hour", "schedule_hours"} {
				if _, ok := changed[name]; ok {
					// The schedule travels whole.
					merged := settingsgroup.Values{}
					for k, v := range current {
						merged[k] = v
					}

					for k, v := range changed {
						merged[k] = v
					}

					days, _ := merged["schedule_days"].([]int64)

					return dsmindexing.SetSchedule(ctx, c, dsmindexing.Schedule{
						Mode: settingsgroup.StringOf(merged, "schedule_mode"), Days: days,
						StartHour: settingsgroup.IntOf(merged, "schedule_start_hour"), Duration: settingsgroup.IntOf(merged, "schedule_hours"),
					})
				}
			}

			return nil
		},
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			oneOf := func(name string, allowed ...string) {
				if s := settingsgroup.StringOf(want, name); s != nil {
					for _, a := range allowed {
						if *s == a {
							return
						}
					}

					diags.AddAttributeError(path.Root(name), "Invalid "+name, name+" must be `"+allowed[0]+"` or `"+allowed[1]+"`.")
				}
			}

			oneOf("thumbnail_quality", "normal", "high")
			oneOf("schedule_mode", dsmindexing.ModeAlways, dsmindexing.ModeSchedule)

			ranged := func(name string, lo, hi int64) {
				if n := settingsgroup.IntOf(want, name); n != nil && (*n < lo || *n > hi) {
					diags.AddAttributeError(path.Root(name), "Out of range", name+" is out of range.")
				}
			}

			ranged("schedule_start_hour", 0, 23)
			ranged("schedule_hours", 1, 24)

			if mode := settingsgroup.StringOf(want, "schedule_mode"); mode != nil && *mode == dsmindexing.ModeAlways {
				if name := scheduleSetting(want); name != "" {
					diags.AddAttributeError(path.Root(name), "Schedule in always mode",
						name+" applies only in schedule mode: set schedule_mode = \"schedule\", or leave "+name+" unset.")
				}
			}

			if days, ok := want["schedule_days"].([]int64); ok {
				for _, d := range days {
					if d < 0 || d > 6 {
						diags.AddAttributeError(path.Root("schedule_days"), "Invalid day", "schedule_days holds days from 0 (Sunday) to 6 (Saturday).")
					}
				}
			}
		},
	})
}

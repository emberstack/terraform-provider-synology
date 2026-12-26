package upgrade

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Set writes the update policy, the schedule, or both, whichever is not nil;
// DSM keeps the one it is not sent. The schedule is sent whole, as DSM
// refuses part of one. Set changes the settings only: DSM itself then checks
// for, downloads and installs updates as the policy says.
func Set(ctx context.Context, c *client.Client, policy *string, schedule *Schedule) error {
	p := client.Params{}

	if policy != nil {
		p["autoupdate_type"] = *policy
	}

	if schedule != nil {
		p["schedule"] = map[string]any{"week_day": dsm.FormatDays(schedule.Days), "hour": schedule.Hour, "minute": schedule.Minute}
	}

	return c.Call(ctx, MethodSettingSet, p, nil)
}

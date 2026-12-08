// Package upgrade holds synology_dsm_update: Control Panel > Update & Restore
// > DSM Update > Update Settings.
package upgrade

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmupgrade "github.com/emberstack/terraform-provider-synology/internal/dsm/upgrade"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewDSMUpdateResource,
	},
}

// The resource's settings.
const (
	autoUpdate     = "auto_update"
	scheduleDays   = "schedule_days"
	scheduleHour   = "schedule_hour"
	scheduleMinute = "schedule_minute"
)

// policy is one update policy: the name a configuration uses, after the
// label in DSM's Update Settings dialog, and the value DSM keeps in
// autoupdate_type.
type policy struct{ name, wire, label string }

// policies are the dialog's choices, in its order.
var policies = []policy{
	{"important", dsmupgrade.AutoUpdateImportant, "Automatically install important updates"},
	{"latest", dsmupgrade.AutoUpdateLatest, "Automatically install the latest updates"},
	{"notify", dsmupgrade.AutoUpdateNotify, "Notify me and let me decide whether to install the update"},
}

// policyName returns the name of DSM's value wire, or wire itself for a value
// the dialog does not offer.
func policyName(wire string) string {
	for _, p := range policies {
		if p.wire == wire {
			return p.name
		}
	}

	return wire
}

// policyWire returns DSM's value for the policy name.
func policyWire(name string) (string, bool) {
	for _, p := range policies {
		if p.name == name {
			return p.wire, true
		}
	}

	return "", false
}

func autoUpdateChoices() string {
	quoted := make([]string, 0, len(policies))
	for _, p := range policies {
		quoted = append(quoted, `"`+p.name+`"`)
	}

	return strings.Join(quoted, ", ")
}

func autoUpdateDescription() string {
	parts := make([]string, 0, len(policies))
	for _, p := range policies {
		parts = append(parts, "`"+p.name+"` is \""+p.label+"\" (DSM's `"+p.wire+"`)")
	}

	return "What DSM does when a DSM update is available, named after the choices in DSM's Update Settings dialog: " +
		strings.Join(parts, "; ") + ". Important updates are those that fix security vulnerabilities and other issues. " +
		"A value DSM reports that is none of these is shown as DSM names it and cannot be configured."
}

// scheduleUse ends the schedule settings' descriptions.
const scheduleUse = " DSM keeps the schedule under `notify` too; its Update Settings dialog shows it only for an automatic policy."

// NewDSMUpdateResource returns the synology_dsm_update resource.
func NewDSMUpdateResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "dsm_update",
		Group:    "dsm_update",
		Kind:     "DSM update settings",
		Description: "DSM's update policy and schedule (Control Panel > Update & Restore > DSM Update > Update Settings). " +
			"The resource sets them only: it never checks for, downloads or installs an update, never cancels one, and " +
			"never restarts DSM. A policy that installs updates automatically lets DSM itself download and install them at " +
			"the scheduled time, restarting when an update needs it.",
		Settings: []settingsgroup.Setting{
			{
				Name: autoUpdate, Kind: settingsgroup.String,
				Description: autoUpdateDescription(),
			},
			{Name: scheduleDays, Kind: settingsgroup.IntSet, Description: "The days DSM installs updates on: 0 (Sunday) to 6 (Saturday), at least one." + scheduleUse},
			{Name: scheduleHour, Kind: settingsgroup.Int, Description: "The hour DSM installs updates at, 0 to 23, in DSM's time zone." + scheduleUse},
			{Name: scheduleMinute, Kind: settingsgroup.Int, Description: "The minute DSM installs updates at, 0 to 59." + scheduleUse},
		},
		// A schedule write re-sends the parts of the schedule it does not
		// change, read under this lock.
		Lock: "SYNO.Core.Upgrade.Setting",
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			s, err := dsmupgrade.GetSettings(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			if s.AutoUpdate != nil {
				v[autoUpdate] = policyName(*s.AutoUpdate)
			}

			if s.Schedule != nil {
				v[scheduleDays] = s.Schedule.Days
				v[scheduleHour] = s.Schedule.Hour
				v[scheduleMinute] = s.Schedule.Minute
			}

			return v, nil
		},
		Send: send,
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			if p := settingsgroup.StringOf(want, autoUpdate); p != nil {
				if _, ok := policyWire(*p); !ok {
					diags.AddAttributeError(path.Root(autoUpdate), "Invalid auto_update",
						"auto_update must be one of "+autoUpdateChoices()+"; got \""+*p+"\".")
				}
			}

			if days, ok := want[scheduleDays].([]int64); ok {
				if len(days) == 0 {
					diags.AddAttributeError(path.Root(scheduleDays), "Empty schedule_days", "The update schedule needs at least one day.")
				}

				if slices.ContainsFunc(days, func(d int64) bool { return d < 0 || d > 6 }) {
					diags.AddAttributeError(path.Root(scheduleDays), "Invalid schedule_days", "Days are 0 (Sunday) to 6 (Saturday).")
				}
			}

			if h := settingsgroup.IntOf(want, scheduleHour); h != nil && (*h < 0 || *h > 23) {
				diags.AddAttributeError(path.Root(scheduleHour), "Invalid schedule_hour", "schedule_hour must be 0 to 23.")
			}

			if m := settingsgroup.IntOf(want, scheduleMinute); m != nil && (*m < 0 || *m > 59) {
				diags.AddAttributeError(path.Root(scheduleMinute), "Invalid schedule_minute", "schedule_minute must be 0 to 59.")
			}
		},
	})
}

// send writes the changed policy and schedule in one set. DSM takes a
// schedule only whole, so a change to part of it sends the rest as DSM has
// it.
func send(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
	var schedule *dsmupgrade.Schedule

	if _, days := changed[scheduleDays]; days || changed[scheduleHour] != nil || changed[scheduleMinute] != nil {
		merged := map[string]any{}
		for _, name := range []string{scheduleDays, scheduleHour, scheduleMinute} {
			if v, ok := changed[name]; ok {
				merged[name] = v
			} else if v, ok := current[name]; ok {
				merged[name] = v
			}
		}

		days, _ := merged[scheduleDays].([]int64)
		hour, minute := settingsgroup.IntOf(merged, scheduleHour), settingsgroup.IntOf(merged, scheduleMinute)

		if days == nil || hour == nil || minute == nil {
			return kit.Problemf("DSM reports no update schedule, and takes a schedule only whole: configure " +
				"schedule_days, schedule_hour and schedule_minute together")
		}

		schedule = &dsmupgrade.Schedule{Days: days, Hour: *hour, Minute: *minute}
	}

	var wire *string

	if name := settingsgroup.StringOf(changed, autoUpdate); name != nil {
		w, ok := policyWire(*name)
		if !ok {
			return kit.Problemf("auto_update %q is not an update policy", *name)
		}

		wire = &w
	}

	return dsmupgrade.Set(ctx, c, wire, schedule)
}

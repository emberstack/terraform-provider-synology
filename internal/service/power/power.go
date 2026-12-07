// Package power holds synology_power_recovery and
// synology_power_disk_hibernation: Control Panel > Hardware & Power.
package power

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmpower "github.com/emberstack/terraform-provider-synology/internal/dsm/power"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewPowerDiskHibernationResource,
		NewPowerRecoveryResource,
	},
}

// NewPowerRecoveryResource returns the synology_power_recovery resource.
func NewPowerRecoveryResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "power_recovery",
		Group:    "power_recovery",
		Kind:     "power recovery setting",
		Description: "Power recovery (Control Panel > Hardware & Power > General). Wake-on-LAN is not managed: a write sends DSM's " +
			"Wake-on-LAN switches back as they are.",
		Settings: []settingsgroup.Setting{
			{Name: "restore_power", Kind: settingsgroup.Bool, Description: "Whether DSM starts again by itself when power returns after a power failure."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			r, err := dsmpower.GetRecovery(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.BoolValue(v, "restore_power", r.RestorePower)

			return v, nil
		},
		// The Wake-on-LAN switches DSM has go back with the write, as DSM's
		// form sends them.
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			now, err := dsmpower.GetRecovery(ctx, c)
			if err != nil {
				return err
			}

			return dsmpower.SetRecovery(ctx, c, *settingsgroup.BoolOf(changed, "restore_power"), now)
		},
	})
}

func idleChoices() string {
	out := make([]string, 0, len(dsmpower.IdleMinutes))
	for _, m := range dsmpower.IdleMinutes {
		out = append(out, fmt.Sprint(m))
	}

	return strings.Join(out, ", ")
}

// NewPowerDiskHibernationResource returns the synology_power_disk_hibernation
// resource.
func NewPowerDiskHibernationResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "power_disk_hibernation",
		Group:    "disk_hibernation",
		Kind:     "disk hibernation settings",
		Description: "Disk hibernation (Control Panel > Hardware & Power > HDD Hibernation). " +
			"Automatic power-off after hibernation is not managed: it can switch the NAS off.",
		Settings: []settingsgroup.Setting{
			{Name: "internal_idle_minutes", Kind: settingsgroup.Int, Description: "Minutes of inactivity before internal disks hibernate: one of " + idleChoices() + "; 0 never."},
			{Name: "usb_idle_minutes", Kind: settingsgroup.Int, Description: "Minutes of inactivity before USB disks hibernate: one of " + idleChoices() + "; 0 never."},
			{Name: "log_enabled", Kind: settingsgroup.Bool, Description: "Whether DSM logs when disks hibernate and wake up. DSM keeps it off while both idle times are 0."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			h, err := dsmpower.GetHibernation(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.IntValue(v, "internal_idle_minutes", h.InternalIdle)
			settingsgroup.IntValue(v, "usb_idle_minutes", h.USBIdle)
			settingsgroup.BoolValue(v, "log_enabled", h.Log)

			return v, nil
		},
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			return dsmpower.SetHibernation(ctx, c, dsmpower.Hibernation{
				InternalIdle: settingsgroup.IntOf(changed, "internal_idle_minutes"),
				USBIdle:      settingsgroup.IntOf(changed, "usb_idle_minutes"),
				Log:          settingsgroup.BoolOf(changed, "log_enabled"),
			})
		},
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			for _, name := range []string{"internal_idle_minutes", "usb_idle_minutes"} {
				if n := settingsgroup.IntOf(want, name); n != nil && !slices.Contains(dsmpower.IdleMinutes, *n) {
					diags.AddAttributeError(path.Root(name), "Invalid idle time", name+" must be one of "+idleChoices()+".")
				}
			}
		},
	})
}

package power

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmpower "github.com/emberstack/terraform-provider-synology/internal/dsm/power"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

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
			"Automatic power-off after hibernation is not managed.",
		Settings: []settingsgroup.Setting{
			{Name: "internal_idle_minutes", Kind: settingsgroup.Int, Description: "Minutes of inactivity before internal disks hibernate; 0 never. DSM's UI offers " + idleChoices() + "."},
			{Name: "usb_idle_minutes", Kind: settingsgroup.Int, Description: "Minutes of inactivity before USB disks hibernate; 0 never. DSM's UI offers " + idleChoices() + "."},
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
				if n := settingsgroup.IntOf(want, name); n != nil && *n < 0 {
					diags.AddAttributeError(path.Root(name), "Invalid idle time", name+" must not be negative.")
				}
			}
		},
	})
}

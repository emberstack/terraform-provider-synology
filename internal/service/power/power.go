// Package power holds synology_power_recovery,
// synology_power_disk_hibernation and synology_power_hardware: Control Panel >
// Hardware & Power.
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
		NewPowerHardwareResource,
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

// NewPowerHardwareResource returns the synology_power_hardware resource.
func NewPowerHardwareResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "power_hardware",
		Group:    "hardware",
		Kind:     "fan and LED settings",
		Description: "The fan speed mode and the LED brightness (Control Panel > Hardware & Power > General). " +
			"Power recovery, on the same tab, is `synology_power_recovery`. The LED brightness schedule, the beep settings " +
			"and memory compression are not managed: a brightness write sends DSM's schedule back as it is. " +
			"A NAS offers only the controls its hardware has; a virtual DSM has neither, and reads both settings as null.",
		Settings: []settingsgroup.Setting{
			{Name: "fan_speed_mode", Kind: settingsgroup.String, Description: "The fan speed mode, as DSM names it: " +
				"`fullfan` (Full-speed mode), `coolfan` (Cool mode), `quietfan` (Quiet mode), `quietstopfan` (Low-power mode), " +
				"or `highfan` and `lowfan` (3.5\" and 2.5\" hard disk mode), which models without Cool mode offer instead. A model offers only some " +
				"of them: the apply refuses a mode it does not offer, and any mode on a DSM without fan control. DSM may still " +
				"run the fans faster while an add-in network card or a failed disk temperature sensor needs it."},
			{Name: "led_brightness", Kind: settingsgroup.Int, Description: "The LED brightness, as DSM's slider sets it: 0 turns the " +
				"LEDs off, and the top of the model's range, 3 or 7, is DSM's default brightness. The apply refuses a level above the " +
				"model's range, and any level on a DSM without adjustable LED brightness."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			fan, err := dsmpower.GetFan(ctx, c)
			if err != nil {
				return nil, err
			}

			led, _, err := dsmpower.GetLED(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.StringValue(v, "fan_speed_mode", fan.Mode)
			settingsgroup.IntValue(v, "led_brightness", led.Brightness)

			return v, nil
		},
		Check: func(current, want settingsgroup.Values) error {
			if settingsgroup.StringOf(want, "fan_speed_mode") != nil && settingsgroup.StringOf(current, "fan_speed_mode") == nil {
				return kit.Problemf("DSM reports no fan speed mode: this DSM has no fan control, as a virtual DSM has none. Remove fan_speed_mode.")
			}

			if settingsgroup.IntOf(want, "led_brightness") != nil && settingsgroup.IntOf(current, "led_brightness") == nil {
				return kit.Problemf("DSM reports no LED brightness: this DSM has no adjustable LED brightness, as a virtual DSM has none. Remove led_brightness.")
			}

			return nil
		},
		Send: sendHardware,
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			if m := settingsgroup.StringOf(want, "fan_speed_mode"); m != nil && !slices.Contains(dsmpower.FanModes, *m) {
				diags.AddAttributeError(path.Root("fan_speed_mode"), "Invalid fan speed mode",
					"fan_speed_mode must be one of "+strings.Join(dsmpower.FanModes, ", ")+".")
			}

			if n := settingsgroup.IntOf(want, "led_brightness"); n != nil && (*n < 0 || *n > 7) {
				diags.AddAttributeError(path.Root("led_brightness"), "Invalid LED brightness", "led_brightness must be from 0 to 7.")
			}
		},
	})
}

// sendHardware checks the configured fan mode against the modes the model
// offers and the brightness against its slider's range, then writes them:
// the brightness with DSM's schedule, unchanged.
func sendHardware(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
	mode, level := settingsgroup.StringOf(changed, "fan_speed_mode"), settingsgroup.IntOf(changed, "led_brightness")

	if mode != nil {
		fan, err := dsmpower.GetFan(ctx, c)
		if err != nil {
			return err
		}

		if fan.Offered != nil && !slices.Contains(fan.Offered, *mode) {
			return kit.Problemf("This NAS does not offer the fan speed mode %s; it offers %s.", *mode, offeredList(fan.Offered))
		}
	}

	var led dsmpower.LED

	if level != nil {
		r, err := dsmpower.GetLEDRange(ctx, c)
		if err != nil {
			return err
		}

		if *level < r.Min || *level > r.Max {
			return kit.Problemf("led_brightness must be from %d to %d on this NAS.", r.Min, r.Max)
		}

		if led, _, err = dsmpower.GetLED(ctx, c); err != nil {
			return err
		}
	}

	if mode != nil {
		if err := dsmpower.SetFan(ctx, c, *mode); err != nil {
			return err
		}
	}

	if level != nil {
		return dsmpower.SetLED(ctx, c, *level, led)
	}

	return nil
}

func offeredList(modes []string) string {
	if len(modes) == 0 {
		return "none"
	}

	return strings.Join(modes, ", ")
}

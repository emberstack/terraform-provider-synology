package power

import (
	"context"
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

// NewPowerHardwareResource returns the synology_power_hardware resource.
func NewPowerHardwareResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "power_hardware",
		Group:    "hardware",
		Kind:     "fan and LED settings",
		Description: "The fan speed mode and the LED brightness (Control Panel > Hardware & Power > General). " +
			"Power recovery, on the same tab, is `synology_power_recovery`. The LED brightness schedule, the beep settings " +
			"and memory compression are not managed: a brightness write sends DSM's schedule back as it is. " +
			"A NAS offers only the controls its hardware has; a virtual DSM has neither, and reads both settings as null. " +
			"The writes follow DSM's own form and were not tested on a NAS with fans or adjustable LEDs.",
		Settings: []settingsgroup.Setting{
			{Name: "fan_speed_mode", Kind: settingsgroup.String, Description: "The fan speed mode, as DSM names it: " +
				"`fullfan` (Full-speed mode), `coolfan` (Cool mode), `quietfan` (Quiet mode), `quietstopfan` (Low-power mode), " +
				"or `highfan` and `lowfan` (3.5\" and 2.5\" hard disk mode), which models without Cool mode offer instead. A model offers only some " +
				"of them: the apply refuses a mode it does not offer, and any mode on a DSM without fan control. DSM may still " +
				"run the fans faster while an add-in network card or a failed disk temperature sensor needs it."},
			{Name: "led_brightness", Kind: settingsgroup.Int, Description: "The LED brightness, as DSM's slider sets it: 0 turns the " +
				"LEDs off, and the top of the model's range, such as 3 or 7, is DSM's default brightness. The apply refuses a level " +
				"outside the range DSM reports for the model, and any level on a DSM without adjustable LED brightness."},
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
			settingsgroup.SetSnapshot(v, hardware{fan: fan, led: led})
			settingsgroup.StringValue(v, "fan_speed_mode", fan.Mode)
			settingsgroup.IntValue(v, "led_brightness", led.Brightness)

			return v, nil
		},
		Preflight: checkHardware,
		Send:      sendHardware,
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			kit.CheckOneOf(diags, path.Root("fan_speed_mode"), settingsgroup.StringOf(want, "fan_speed_mode"), dsmpower.FanModes...)

			if n := settingsgroup.IntOf(want, "led_brightness"); n != nil && *n < 0 {
				diags.AddAttributeError(path.Root("led_brightness"), "Invalid LED brightness", "led_brightness must not be negative.")
			}
		},
	})
}

// hardware is what synology_power_hardware reads besides its settings: the
// modes the model offers and the brightness schedule a write sends back.
type hardware struct {
	fan dsmpower.Fan
	led dsmpower.LED
}

// checkHardware refuses a setting DSM reports no control for, and a fan mode
// or a brightness the model does not offer.
func checkHardware(ctx context.Context, c *client.Client, current, changed settingsgroup.Values) error {
	mode, level := settingsgroup.StringOf(changed, "fan_speed_mode"), settingsgroup.IntOf(changed, "led_brightness")

	if mode != nil && settingsgroup.StringOf(current, "fan_speed_mode") == nil {
		return kit.Problemf("DSM reports no fan speed mode: this DSM has no fan control, as a virtual DSM has none. Remove fan_speed_mode.")
	}

	if level != nil && settingsgroup.IntOf(current, "led_brightness") == nil {
		return kit.Problemf("DSM reports no LED brightness: this DSM has no adjustable LED brightness, as a virtual DSM has none. Remove led_brightness.")
	}

	if offered := settingsgroup.SnapshotOf[hardware](current).fan.Offered; mode != nil && offered != nil && !slices.Contains(offered, *mode) {
		return kit.Problemf("This NAS does not offer the fan speed mode %s; it offers %s.", *mode, offeredList(offered))
	}

	if level == nil {
		return nil
	}

	return checkLEDRange(ctx, c, *level)
}

// checkLEDRange refuses a brightness outside the slider's range. The shape
// DSM answers the range in was never recorded, so a range that cannot be read
// stops nothing: DSM and the read-back decide then.
func checkLEDRange(ctx context.Context, c *client.Client, level int64) error {
	r, err := dsmpower.GetLEDRange(ctx, c)

	switch {
	case client.ErrorCode(err) == dsmpower.CodeLEDUnsupported:
		return err
	case err == nil && (level < r.Min || level > r.Max):
		return kit.Problemf("led_brightness must be from %d to %d on this NAS.", r.Min, r.Max)
	}

	return nil
}

// sendHardware writes the changed fan mode and brightness, the brightness
// with DSM's schedule, unchanged.
func sendHardware(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
	if mode := settingsgroup.StringOf(changed, "fan_speed_mode"); mode != nil {
		if err := dsmpower.SetFan(ctx, c, *mode); err != nil {
			return err
		}
	}

	if level := settingsgroup.IntOf(changed, "led_brightness"); level != nil {
		return dsmpower.SetLED(ctx, c, *level, settingsgroup.SnapshotOf[hardware](current).led)
	}

	return nil
}

func offeredList(modes []string) string {
	if len(modes) == 0 {
		return "none"
	}

	return strings.Join(modes, ", ")
}

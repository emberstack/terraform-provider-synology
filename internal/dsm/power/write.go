package power

import (
	"context"
	"strconv"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// SetRecovery writes the power recovery setting, with the Wake-on-LAN
// switches current holds, unchanged: DSM's form sends rc_power_config with a
// wolN for every port it lists.
func SetRecovery(ctx context.Context, c *client.Client, restorePower bool, current Recovery) error {
	p := client.Params{"rc_power_config": restorePower}

	for _, w := range current.WakeOnLAN {
		p["wol"+strconv.FormatInt(w.Port, 10)] = w.Enabled
	}

	return c.Call(ctx, MethodRecoverySet, p, nil)
}

// SetHibernation writes the fields of h that are set; DSM keeps the others.
// It never sends automatic power-off.
func SetHibernation(ctx context.Context, c *client.Client, h Hibernation) error {
	p := client.Params{}

	if h.InternalIdle != nil {
		p["internal_hd_idletime"] = *h.InternalIdle
	}

	if h.USBIdle != nil {
		p["usb_idletime"] = *h.USBIdle
	}

	if h.Log != nil {
		p["enable_log"] = *h.Log
	}

	return c.Call(ctx, MethodHibernationSet, p, nil)
}

// SetFan writes the fan speed mode, one of FanModes.
func SetFan(ctx context.Context, c *client.Client, mode string) error {
	return c.Call(ctx, MethodFanSet, client.Params{"dual_fan_speed": mode}, nil)
}

// SetLED writes the LED brightness, with the schedule current holds,
// unchanged: DSM's form sends its schedule field with the brightness.
func SetLED(ctx context.Context, c *client.Client, brightness int64, current LED) error {
	p := client.Params{"led_brightness": brightness}

	if current.Schedule != nil {
		p["schedule"] = current.Schedule
	}

	return c.Call(ctx, MethodLEDSet, p, nil)
}

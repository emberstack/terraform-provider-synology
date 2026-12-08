package power

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The fan speed modes, as DSM names them: the values of the dual_fan_speed
// radio group in DSM's General tab, with the radios' labels. A virtual DSM
// has no fans, so the names, the keys below and how cool_fan and fan_type
// select the modes are read from DSM's UI code and strings, not from a
// recording.
const (
	FanFull     = "fullfan"      // Full-speed mode
	FanCool     = "coolfan"      // Cool mode
	FanQuiet    = "quietfan"     // Quiet mode
	FanLowPower = "quietstopfan" // Low-power mode
	FanHigh     = "highfan"      // 3.5" hard disk mode, on models whose cool_fan is "no"
	FanLow      = "lowfan"       // 2.5" hard disk mode, on models whose cool_fan is "no"
)

// FanModes lists every fan speed mode DSM's form can send.
var FanModes = []string{FanFull, FanCool, FanQuiet, FanLowPower, FanHigh, FanLow}

// The bits of FanSpeed get's fan_type, as DSM's form reads them.
const (
	fanTypeCool     = 1 // DUAL_MODE_HIGH
	fanTypeQuiet    = 2 // DUAL_MODE_LOW
	fanTypeLowPower = 4 // DUAL_MODE_LOW_STOP
	fanTypeFull     = 8 // DUAL_MODE_FULL
)

// Fan is the fan speed setting.
type Fan struct {
	// Mode is dual_fan_speed, one of FanModes; nil when DSM reports none,
	// as a virtual DSM, which answers get with no data.
	Mode *string
	// Offered are the modes DSM's form offers on this model, from get's
	// cool_fan and fan_type; nil when DSM did not report them.
	Offered []string
}

// GetFan reads the fan speed setting.
func GetFan(ctx context.Context, c *client.Client) (Fan, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodFanGet, client.Params{}, &o); err != nil {
		return Fan{}, err
	}

	return Fan{Mode: o.String("dual_fan_speed"), Offered: offeredFanModes(o.String("cool_fan"), o.Int("fan_type"))}, nil
}

// offeredFanModes returns the modes DSM's form shows: the 3.5" and 2.5" hard
// disk modes where cool_fan is "no"; otherwise the modes fan_type's bits name, without Cool
// and Low-power where cool_fan is "single". The form also greys modes out
// while an add-in network card or failed disk temperature sensors hold the
// fans faster; DSM decides that from values get does not report.
func offeredFanModes(coolFan *string, fanType *int64) []string {
	if coolFan == nil {
		return nil
	}

	if *coolFan == "no" {
		return []string{FanHigh, FanLow}
	}

	if fanType == nil {
		return nil
	}

	bits := []struct {
		bit  int64
		mode string
	}{{fanTypeFull, FanFull}, {fanTypeCool, FanCool}, {fanTypeQuiet, FanQuiet}, {fanTypeLowPower, FanLowPower}}

	offered := []string{}

	for _, b := range bits {
		if *coolFan == "single" && (b.mode == FanCool || b.mode == FanLowPower) {
			continue
		}

		if *fanType&b.bit != 0 {
			offered = append(offered, b.mode)
		}
	}

	return offered
}

// LED is the LED brightness setting.
type LED struct {
	// Brightness is led_brightness: the slider's position, from LEDRange's
	// Min (the LEDs off) to its Max (DSM's default brightness).
	Brightness *int64
	// Schedule is the brightness schedule exactly as get answers it. The
	// provider does not manage it: a write sends it back unchanged, as DSM's
	// form sends its schedule field with the brightness.
	Schedule json.RawMessage
}

// GetLED reads the LED brightness setting. supported is false when DSM
// answers CodeLEDUnsupported, as a virtual DSM does.
func GetLED(ctx context.Context, c *client.Client) (led LED, supported bool, err error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodLEDGet, client.Params{}, &o); err != nil {
		if client.ErrorCode(err) == CodeLEDUnsupported {
			return LED{}, false, nil
		}

		return LED{}, false, err
	}

	led = LED{Brightness: o.Int("led_brightness")}
	if raw, ok := o["schedule"]; ok {
		led.Schedule = raw
	}

	return led, true, nil
}

// LEDRange is the brightness slider's range: 0 to 3 or 0 to 7, by model.
type LEDRange struct {
	Min, Max int64
}

// GetLEDRange reads the brightness slider's range.
func GetLEDRange(ctx context.Context, c *client.Client) (LEDRange, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodLEDRange, client.Params{}, &o); err != nil {
		return LEDRange{}, err
	}

	lo, hi := o.Int("min"), o.Int("max")
	if lo == nil || hi == nil || *lo > *hi {
		return LEDRange{}, &client.UnexpectedReplyError{API: apiLED, Method: MethodLEDRange.Name, What: "the brightness range lacks a min or max"}
	}

	return LEDRange{Min: *lo, Max: *hi}, nil
}

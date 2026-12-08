package power_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	dsmpower "github.com/emberstack/terraform-provider-synology/internal/dsm/power"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccPowerRecovery applies the power recovery DSM has and imports it. A
// virtual DSM refuses to turn power recovery on (3741), so the test does not
// change it; the offline tests cover the change.
func TestAccPowerRecovery(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (bool, error) {
		r, err := dsmpower.GetRecovery(ctx, c)
		if err != nil || r.RestorePower == nil {
			return false, fmt.Errorf("reading power recovery: %w", err)
		}

		return *r.RestorePower, nil
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, v bool) error {
		now, err := dsmpower.GetRecovery(ctx, c)
		if err != nil {
			return err
		}

		return dsmpower.SetRecovery(ctx, c, v, now)
	})

	before, err := read(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	config := func(v bool) string {
		return acctest.LiveConfig(fmt.Sprintf("resource \"synology_power_recovery\" \"test\" {\n  restore_power = %t\n}\n", v))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: config(before), Check: resource.TestCheckResourceAttr("synology_power_recovery.test", "restore_power", fmt.Sprint(before))},
			{ResourceName: "synology_power_recovery.test", ImportState: true, ImportStateId: "power_recovery", ImportStateVerify: true},
			{ResourceName: "synology_power_recovery.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

// hardware is the fan speed mode and LED brightness DSM shows; empty where
// DSM reports none.
type hardware struct {
	Mode       string
	Brightness int64
	HasLED     bool
}

// TestAccPowerHardware applies the fan and LED settings with none configured
// and imports them. On a NAS with fan control or adjustable LEDs it moves the
// fan to another mode it offers and the LEDs to another level, and puts them
// back; on a DSM without them, such as a virtual DSM, it checks that each
// setting is refused before anything is sent.
func TestAccPowerHardware(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (hardware, error) {
		fan, err := dsmpower.GetFan(ctx, c)
		if err != nil {
			return hardware{}, fmt.Errorf("reading the fan speed: %w", err)
		}

		led, _, err := dsmpower.GetLED(ctx, c)
		if err != nil {
			return hardware{}, fmt.Errorf("reading the LED brightness: %w", err)
		}

		h := hardware{HasLED: led.Brightness != nil}
		if fan.Mode != nil {
			h.Mode = *fan.Mode
		}

		if led.Brightness != nil {
			h.Brightness = *led.Brightness
		}

		return h, nil
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, h hardware) error {
		if h.Mode != "" {
			if err := dsmpower.SetFan(ctx, c, h.Mode); err != nil {
				return err
			}
		}

		if !h.HasLED {
			return nil
		}

		led, _, err := dsmpower.GetLED(ctx, c)
		if err != nil {
			return err
		}

		return dsmpower.SetLED(ctx, c, h.Brightness, led)
	})

	ctx := context.Background()

	fan, err := dsmpower.GetFan(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	before, err := read(ctx)
	if err != nil {
		t.Fatal(err)
	}

	config := func(body string) string {
		return acctest.LiveConfig("resource \"synology_power_hardware\" \"test\" {\n" + body + "}\n")
	}

	steps := []resource.TestStep{
		{Config: config(""), Check: resource.TestCheckResourceAttr("synology_power_hardware.test", "id", "hardware")},
		{ResourceName: "synology_power_hardware.test", ImportState: true, ImportStateId: "hardware", ImportStateVerify: true},
		{ResourceName: "synology_power_hardware.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
	}

	switch other := slices.IndexFunc(fan.Offered, func(m string) bool { return m != before.Mode }); {
	case before.Mode == "":
		steps = append(steps, resource.TestStep{Config: config("  fan_speed_mode = \"coolfan\"\n"), ExpectError: regexp.MustCompile(`DSM reports no fan speed mode`)})
	case other >= 0:
		mode := fan.Offered[other]
		steps = append(steps, resource.TestStep{
			Config: config(fmt.Sprintf("  fan_speed_mode = %q\n", mode)),
			Check:  resource.TestCheckResourceAttr("synology_power_hardware.test", "fan_speed_mode", mode),
		})
	}

	if before.HasLED {
		// 0 and 1 are on every model's slider.
		level := int64(1)
		if before.Brightness == 1 {
			level = 0
		}

		steps = append(steps, resource.TestStep{
			Config: config(fmt.Sprintf("  led_brightness = %d\n", level)),
			Check:  resource.TestCheckResourceAttr("synology_power_hardware.test", "led_brightness", fmt.Sprint(level)),
		})
	} else {
		steps = append(steps, resource.TestStep{Config: config("  led_brightness = 3\n"), ExpectError: regexp.MustCompile(`DSM reports no LED brightness`)})
	}

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: acctest.LiveFactories(), Steps: steps})
}

// TestAccPowerDiskHibernation sets the idle times and the log, and puts them
// back.
func TestAccPowerDiskHibernation(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmpower.Hibernation, error) {
			h, err := dsmpower.GetHibernation(ctx, c)
			if err != nil || h.InternalIdle == nil || h.USBIdle == nil || h.Log == nil {
				return dsmpower.Hibernation{}, fmt.Errorf("reading hibernation: %w", err)
			}

			return dsmpower.Hibernation{InternalIdle: h.InternalIdle, USBIdle: h.USBIdle, Log: h.Log}, nil
		},
		func(ctx context.Context, h dsmpower.Hibernation) error { return dsmpower.SetHibernation(ctx, c, h) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig("resource \"synology_power_disk_hibernation\" \"test\" {\n  internal_idle_minutes = 20\n  usb_idle_minutes      = 30\n  log_enabled           = true\n}\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_power_disk_hibernation.test", "internal_idle_minutes", "20"),
					resource.TestCheckResourceAttr("synology_power_disk_hibernation.test", "usb_idle_minutes", "30"),
					resource.TestCheckResourceAttr("synology_power_disk_hibernation.test", "log_enabled", "true"),
				),
			},
			{ResourceName: "synology_power_disk_hibernation.test", ImportState: true, ImportStateId: "disk_hibernation", ImportStateVerify: true},
			{
				Config: acctest.LiveConfig("resource \"synology_power_disk_hibernation\" \"test\" {\n  usb_idle_minutes = 60\n}\n"),
				Check:  resource.TestCheckResourceAttr("synology_power_disk_hibernation.test", "usb_idle_minutes", "60"),
			},
		},
	})
}

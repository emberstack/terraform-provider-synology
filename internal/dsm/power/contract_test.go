package power_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/power"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how power recovery, disk hibernation, the fan speed and the LED
// brightness answer: each set sends the values DSM already has, so the DSM is
// left as it was. A virtual DSM has neither fans nor LEDs: it reports no fan
// mode and answers the LED reads with 3790, so its run sends neither set.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	r, err := power.GetRecovery(ctx, c)
	if err != nil || r.RestorePower == nil {
		t.Fatalf("get power recovery = %+v, %v", r, err)
	}

	if err := power.SetRecovery(ctx, c, *r.RestorePower, r); err != nil {
		t.Errorf("set power recovery: %v", err)
	}

	h, err := power.GetHibernation(ctx, c)
	if err != nil || h.InternalIdle == nil || h.USBIdle == nil || h.Log == nil {
		t.Fatalf("get hibernation = %+v, %v", h, err)
	}

	if err := power.SetHibernation(ctx, c, h); err != nil {
		t.Errorf("set hibernation: %v", err)
	}

	// A partial set keeps the keys it does not carry.
	if err := power.SetHibernation(ctx, c, power.Hibernation{Log: h.Log}); err != nil {
		t.Errorf("set hibernation log only: %v", err)
	}

	if got, err := power.GetHibernation(ctx, c); err != nil || *got.InternalIdle != *h.InternalIdle || *got.USBIdle != *h.USBIdle {
		t.Errorf("after a partial set hibernation reads %+v, %v; want the idle times kept", got, err)
	}

	fan, err := power.GetFan(ctx, c)
	if err != nil {
		t.Fatalf("get fan speed: %v", err)
	}

	if fan.Mode != nil {
		if err := power.SetFan(ctx, c, *fan.Mode); err != nil {
			t.Errorf("set fan speed: %v", err)
		}
	}

	led, supported, err := power.GetLED(ctx, c)
	if err != nil {
		t.Fatalf("get LED brightness: %v", err)
	}

	if supported && led.Brightness != nil {
		if _, err := power.GetLEDRange(ctx, c); err != nil {
			t.Errorf("get LED brightness range: %v", err)
		}

		if err := power.SetLED(ctx, c, *led.Brightness, led); err != nil {
			t.Errorf("set LED brightness: %v", err)
		}
	}
}

func TestPowerContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Hardware.PowerRecovery.", "SYNO.Core.Hardware.Hibernation.",
		"SYNO.Core.Hardware.FanSpeed.", "SYNO.Core.Hardware.Led.Brightness.")
}

func TestAccPowerContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	contract(t, c)
}

package power_test

import (
	"context"
	"fmt"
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

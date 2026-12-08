package power_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func holds(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(api)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

func sent(f *dsmfake.Fake, apiMethod string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.LastKeys(apiMethod); !slices.Equal(got, want) {
			return fmt.Errorf("the last %s sent %v, want %v", apiMethod, got, want)
		}

		return nil
	}
}

const (
	recoveryAPI    = "SYNO.Core.Hardware.PowerRecovery"
	hibernationAPI = "SYNO.Core.Hardware.Hibernation"
)

func TestPowerRecovery(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             holds(f, recoveryAPI, "rc_power_config", true),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `resource "synology_power_recovery" "test" { restore_power = true }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_power_recovery.test", "id", "power_recovery"),
					holds(f, recoveryAPI, "rc_power_config", true),
				),
			},
			{ResourceName: "synology_power_recovery.test", ImportState: true, ImportStateId: "power_recovery", ImportStateVerify: true},
			{ResourceName: "synology_power_recovery.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				ResourceName: "synology_power_recovery.test", ImportState: true, ImportStateId: "power",
				ExpectError: regexp.MustCompile(`only\s+import\s+ID\s+is\s+"power_recovery"`),
			},
		},
	})
}

func TestPowerDiskHibernation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "synology_power_disk_hibernation" "test" {
  internal_idle_minutes = 20
  usb_idle_minutes      = 30
  log_enabled           = true
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, hibernationAPI, "internal_hd_idletime", 20),
					holds(f, hibernationAPI, "usb_idletime", 30),
					holds(f, hibernationAPI, "enable_log", true),
					sent(f, hibernationAPI+".set", "enable_log", "internal_hd_idletime", "usb_idletime"),
				),
			},
			{
				// Only the changed key is sent; automatic power-off never.
				Config: acctest.FakeConfig(f, `
resource "synology_power_disk_hibernation" "test" {
  internal_idle_minutes = 60
  usb_idle_minutes      = 30
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, hibernationAPI, "internal_hd_idletime", 60),
					holds(f, hibernationAPI, "enable_log", true),
					sent(f, hibernationAPI+".set", "internal_hd_idletime"),
					holds(f, hibernationAPI, "auto_poweroff_enable", false),
				),
			},
			{ResourceName: "synology_power_disk_hibernation.test", ImportState: true, ImportStateId: "disk_hibernation", ImportStateVerify: true},
		},
	})
}

func TestPowerDiskHibernationValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `resource "synology_power_disk_hibernation" "test" { internal_idle_minutes = 25 }`),
			ExpectError: regexp.MustCompile(`internal_idle_minutes must be one of 0, 10, 15`),
		}},
	})

	if n := f.Calls(hibernationAPI + ".get"); n != 0 {
		t.Errorf("%d get calls; validation must not reach DSM", n)
	}
}

// changeAfterPlan changes a DSM setting once the plan is made, as DSM itself
// does when one setting forces another (the hibernation log is kept off
// while both idle times are 0), or as a change in DSM between a saved plan
// and its apply does.
type changeAfterPlan struct {
	f        *dsmfake.Fake
	api, key string
	value    any
}

func (c changeAfterPlan) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	c.f.ChangeSetting(c.api, c.key, c.value)
}

// The configuration manages the idle times only. When an update is due, the
// settings it leaves unset are planned as unknown, so the apply's read-back
// may find enable_log changed without Terraform rejecting the result; a plan
// with nothing to do stays empty.
func TestPowerDiskHibernationUnmanagedChangeDuringApply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(hibernationAPI, "internal_hd_idletime", 10.0)
	f.ChangeSetting(hibernationAPI, "enable_log", true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, `resource "synology_power_disk_hibernation" "test" { internal_idle_minutes = 10 }`)},
			{
				// Both idle times become 0: DSM turns the log off by itself.
				Config: acctest.FakeConfig(f, `resource "synology_power_disk_hibernation" "test" { internal_idle_minutes = 0 }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue("synology_power_disk_hibernation.test", tfjsonpath.New("log_enabled")),
						plancheck.ExpectUnknownValue("synology_power_disk_hibernation.test", tfjsonpath.New("usb_idle_minutes")),
						changeAfterPlan{f: f, api: hibernationAPI, key: "enable_log", value: false},
					},
				},
				Check: resource.TestCheckResourceAttr("synology_power_disk_hibernation.test", "log_enabled", "false"),
			},
			{
				Config: acctest.FakeConfig(f, `resource "synology_power_disk_hibernation" "test" { internal_idle_minutes = 0 }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A power recovery write sends DSM's Wake-on-LAN switches back as they are,
// as DSM's form does.
func TestPowerRecoveryKeepsWakeOnLAN(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetWakeOnLAN(1, true)
	f.SetWakeOnLAN(2, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `resource "synology_power_recovery" "test" { restore_power = true }`),
			Check: resource.ComposeAggregateTestCheckFunc(
				holds(f, recoveryAPI, "rc_power_config", true),
				sent(f, recoveryAPI+".set", "rc_power_config", "wol1", "wol2"),
				func(*terraform.State) error {
					if on, listed := f.WakeOnLAN(1); !on || !listed {
						return fmt.Errorf("port 1's Wake-on-LAN switch is %t (listed %t), want it kept on", on, listed)
					}

					if on, _ := f.WakeOnLAN(2); on {
						return fmt.Errorf("port 2's Wake-on-LAN switch is on, want it kept off")
					}

					return nil
				},
			),
		}},
	})
}

const (
	fanAPI = "SYNO.Core.Hardware.FanSpeed"
	ledAPI = "SYNO.Core.Hardware.Led.Brightness"

	// ledSchedule stands for the brightness schedule DSM keeps, which a
	// brightness write sends back unchanged.
	ledSchedule = "tfacc-schedule"
)

func fanIs(f *dsmfake.Fake, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.FanMode(); got != want {
			return fmt.Errorf("DSM's fan speed mode is %q, want %q", got, want)
		}

		return nil
	}
}

func ledIs(f *dsmfake.Fake, want int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.LEDBrightness(); got != want {
			return fmt.Errorf("DSM's LED brightness is %d, want %d", got, want)
		}

		return nil
	}
}

func calls(f *dsmfake.Fake, apiMethod string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(apiMethod); got != want {
			return fmt.Errorf("%d %s calls, want %d", got, apiMethod, want)
		}

		return nil
	}
}

// A NAS with Cool mode and an eight-level LED slider: the mode and the
// brightness are written, the schedule goes back unchanged, and a setting
// left unset is not managed. Destroy leaves both as they are.
func TestPowerHardware(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFanControl("yes", 1|2|4|8, "fullfan")
	f.SetLEDControl(7, 7, ledSchedule)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(fanIs(f, "coolfan"), ledIs(f, 0)),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "synology_power_hardware" "test" {
  fan_speed_mode = "coolfan"
  led_brightness = 3
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_power_hardware.test", "id", "hardware"),
					resource.TestCheckResourceAttr("synology_power_hardware.test", "fan_speed_mode", "coolfan"),
					resource.TestCheckResourceAttr("synology_power_hardware.test", "led_brightness", "3"),
					fanIs(f, "coolfan"), ledIs(f, 3),
					sent(f, fanAPI+".set", "dual_fan_speed"),
					sent(f, ledAPI+".set", "led_brightness", "schedule"),
				),
			},
			{ResourceName: "synology_power_hardware.test", ImportState: true, ImportStateId: "hardware", ImportStateVerify: true},
			{ResourceName: "synology_power_hardware.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				ResourceName: "synology_power_hardware.test", ImportState: true, ImportStateId: "power_hardware",
				ExpectError: regexp.MustCompile(`only\s+import\s+ID\s+is\s+"hardware"`),
			},
			{
				// The fan mode is no longer managed: only the brightness is written.
				Config: acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { led_brightness = 0 }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					ledIs(f, 0), fanIs(f, "coolfan"),
					calls(f, fanAPI+".set", 1),
					resource.TestCheckResourceAttr("synology_power_hardware.test", "fan_speed_mode", "coolfan"),
				),
			},
		},
	})
}

// A change made in DSM shows in the next plan, and the apply puts the
// configured mode back.
func TestPowerHardwareDrift(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFanControl("yes", 1|2|8, "coolfan")

	config := acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { fan_speed_mode = "coolfan" }`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config, Check: calls(f, fanAPI+".set", 0)},
			{
				PreConfig: func() { f.SetFanControl("yes", 1|2|8, "quietfan") },
				Config:    config,
				Check:     resource.ComposeAggregateTestCheckFunc(fanIs(f, "coolfan"), calls(f, fanAPI+".set", 1)),
			},
		},
	})
}

// The modes a model offers come from cool_fan and fan_type, as in DSM's
// form: a model without Cool mode offers the 3.5" and 2.5" hard disk modes
// only, a single-mode model only the modes fan_type names, without Cool and
// Low-power.
func TestPowerHardwareFanModesOffered(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, coolFan       string
		fanType             int64
		start, set, refused string
		offered             string
	}{
		{name: "no cool mode", coolFan: "no", start: "highfan", set: "lowfan", refused: "quietfan", offered: "highfan, lowfan"},
		{name: "single", coolFan: "single", fanType: 1 | 2 | 4 | 8, start: "fullfan", set: "quietfan", refused: "coolfan", offered: "fullfan, quietfan"},
		{name: "dual without low-power", coolFan: "yes", fanType: 1 | 2 | 8, start: "quietfan", set: "fullfan", refused: "quietstopfan", offered: "fullfan, coolfan, quietfan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.SetFanControl(tc.coolFan, tc.fanType, tc.start)

			config := func(mode string) string {
				return acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { fan_speed_mode = "`+mode+`" }`)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: config(tc.set), Check: fanIs(f, tc.set)},
					{
						Config:      config(tc.refused),
						ExpectError: regexp.MustCompile(`does not offer the fan speed mode\s+` + tc.refused + `;\s+it\s+offers\s+` + strings.ReplaceAll(tc.offered, " ", `\s+`)),
					},
				},
			})

			if got := f.FanMode(); got != tc.set {
				t.Errorf("DSM's fan speed mode is %q after the refusal, want %q kept", got, tc.set)
			}
		})
	}
}

// A fan mode or level outside what any model offers is refused at plan time,
// and a brightness above the model's slider before anything is sent. The
// last step's configuration is valid, for the destroy that ends the test.
func TestPowerHardwareRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFanControl("yes", 1|2|8, "fullfan")
	f.SetLEDControl(3, 3, ledSchedule)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { fan_speed_mode = "cool" }`),
				ExpectError: regexp.MustCompile(`fan_speed_mode must be one of fullfan, coolfan, quietfan, quietstopfan,\s+highfan,\s+lowfan`),
			},
			{
				Config:      acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { led_brightness = 8 }`),
				ExpectError: regexp.MustCompile(`led_brightness must be from 0 to 7`),
			},
			{
				Config:      acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { led_brightness = 5 }`),
				ExpectError: regexp.MustCompile(`led_brightness must be from 0 to 3 on this NAS`),
			},
		},
	})

	if n := f.Calls(ledAPI + ".set"); n != 0 {
		t.Errorf("%d LED brightness sets; every step must be refused before sending", n)
	}
}

// A virtual DSM has neither fans nor LEDs: the resource reads both as null,
// imports, and refuses either setting before sending (the fake fails the test
// on a set).
func TestPowerHardwareVirtualDSM(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `resource "synology_power_hardware" "test" {}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("synology_power_hardware.test", "fan_speed_mode"),
					resource.TestCheckNoResourceAttr("synology_power_hardware.test", "led_brightness"),
				),
			},
			{ResourceName: "synology_power_hardware.test", ImportState: true, ImportStateId: "hardware", ImportStateVerify: true},
			{
				Config:      acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { fan_speed_mode = "coolfan" }`),
				ExpectError: regexp.MustCompile(`DSM reports no fan speed mode`),
			},
			{
				Config:      acctest.FakeConfig(f, `resource "synology_power_hardware" "test" { led_brightness = 3 }`),
				ExpectError: regexp.MustCompile(`DSM reports no LED brightness`),
			},
		},
	})
}

package power_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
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

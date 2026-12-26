package upgrade_test

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	settingAPI = "SYNO.Core.Upgrade.Setting"
	res        = "synology_dsm_update.test"
)

func holds(f *dsmfake.Fake, policy string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(settingAPI)["autoupdate_type"]; got != policy {
			return fmt.Errorf("DSM autoupdate_type = %v, want %q", got, policy)
		}

		return nil
	}
}

func sent(f *dsmfake.Fake, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.LastKeys(settingAPI + ".set"); !slices.Equal(got, want) {
			return fmt.Errorf("the last set sent %v, want %v", got, want)
		}

		return nil
	}
}

func config(f *dsmfake.Fake, policy string) string {
	return acctest.FakeConfig(f, `resource "synology_dsm_update" "test" { auto_update = "`+policy+`" }`)
}

// Each policy is written alone, as DSM names it, and read back by the
// dialog's name; destroy leaves DSM's policy as it is.
func TestDSMUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             holds(f, "notify"),
		Steps: []resource.TestStep{
			{
				Config: config(f, "important"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "dsm_update"),
					resource.TestCheckResourceAttr(res, "auto_update", "important"),
					holds(f, "hotfix-security"),
					sent(f, "autoupdate_type"),
				),
			},
			{ResourceName: res, ImportState: true, ImportStateId: "dsm_update", ImportStateVerify: true},
			{ResourceName: res, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				ResourceName: res, ImportState: true, ImportStateId: "update",
				ExpectError: regexp.MustCompile(`only\s+import\s+ID\s+is\s+"dsm_update"`),
			},
			{
				Config: config(f, "latest"),
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(res, "auto_update", "latest"), holds(f, "hotfix")),
			},
			{
				Config: config(f, "notify"),
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(res, "auto_update", "notify"), holds(f, "notify")),
			},
			{Config: config(f, "notify"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

// A policy DSM already has is not sent again.
func TestDSMUpdateNoWriteWhenSame(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "notify"),
			Check: func(*terraform.State) error {
				if n := f.Calls(settingAPI + ".set"); n != 0 {
					return fmt.Errorf("%d set calls; DSM already had the policy", n)
				}

				return nil
			},
		}},
	})
}

// A name the provider does not offer, DSM's own names for the automatic
// policies included, is refused before DSM is asked.
func TestDSMUpdateValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	steps := []resource.TestStep{}
	for _, name := range []string{"hotfix", "hotfix-security", "off"} {
		steps = append(steps, resource.TestStep{
			Config:      config(f, name),
			ExpectError: regexp.MustCompile(`auto_update must be one of "important", "latest", "notify"; got\s+"` + regexp.QuoteMeta(name) + `"`),
		})
	}

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})

	if n := f.Calls(settingAPI + ".get"); n != 0 {
		t.Errorf("%d get calls; validation must not reach DSM", n)
	}
}

// Left unset, the policy is not managed: state shows what DSM has, a value
// the dialog does not offer as DSM names it, and a change made in DSM plans
// nothing.
func TestDSMUpdateUnmanaged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(settingAPI, "autoupdate_type", "tfacc-other")

	unset := acctest.FakeConfig(f, `resource "synology_dsm_update" "test" {}`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: unset, Check: resource.TestCheckResourceAttr(res, "auto_update", "tfacc-other")},
			{
				PreConfig:        func() { f.ChangeSetting(settingAPI, "autoupdate_type", "hotfix") },
				Config:           unset,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "auto_update", "latest"),
					func(*terraform.State) error {
						if n := f.Calls(settingAPI + ".set"); n != 0 {
							return fmt.Errorf("%d set calls; an unset policy is never written", n)
						}

						return nil
					},
				),
			},
		},
	})
}

func holdsSchedule(f *dsmfake.Fake, days string, hour, minute float64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		want := map[string]any{"week_day": days, "hour": hour, "minute": minute}
		if got := f.Settings(settingAPI)["schedule"]; !reflect.DeepEqual(got, want) {
			return fmt.Errorf("DSM schedule = %v, want %v", got, want)
		}

		return nil
	}
}

// The schedule goes to DSM whole, in the same set as a changed policy; a
// change to part of it sends the rest as DSM has it.
func TestDSMUpdateSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "synology_dsm_update" "test" {
  auto_update     = "important"
  schedule_days   = [4, 1]
  schedule_hour   = 3
  schedule_minute = 0
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, "hotfix-security"),
					holdsSchedule(f, "1,4", 3, 0),
					sent(f, "autoupdate_type", "schedule"),
					resource.TestCheckResourceAttr(res, "schedule_days.#", "2"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_dsm_update" "test" {
  auto_update     = "important"
  schedule_days   = [4, 1]
  schedule_hour   = 5
  schedule_minute = 0
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(holdsSchedule(f, "1,4", 5, 0), sent(f, "schedule")),
			},
			{
				// Only the minute is managed: the days and the hour go back as
				// DSM has them.
				Config: acctest.FakeConfig(f, `resource "synology_dsm_update" "test" { schedule_minute = 45 }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, "hotfix-security"),
					holdsSchedule(f, "1,4", 5, 45),
					sent(f, "schedule"),
					resource.TestCheckResourceAttr(res, "schedule_hour", "5"),
				),
			},
			{ResourceName: res, ImportState: true, ImportStateId: "dsm_update", ImportStateVerify: true},
		},
	})
}

// A schedule DSM would refuse is refused before DSM is asked.
func TestDSMUpdateScheduleValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	cases := map[string]string{
		"schedule_hour = 24":      `schedule_hour must be 0 to 23`,
		"schedule_minute = 60":    `schedule_minute must be 0 to 59`,
		"schedule_minute = -1":    `schedule_minute must be 0 to 59`,
		"schedule_days = [7]":     `Days are 0 \(Sunday\) to 6 \(Saturday\)`,
		"schedule_days = []":      `needs at least one day`,
		`auto_update = "hotfix "`: `auto_update must be one of`,
	}

	steps := []resource.TestStep{}
	for body, want := range cases {
		steps = append(steps, resource.TestStep{
			Config:      acctest.FakeConfig(f, "resource \"synology_dsm_update\" \"test\" {\n  "+body+"\n}\n"),
			ExpectError: regexp.MustCompile(want),
		})
	}

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})

	if n := f.Calls(settingAPI + ".get"); n != 0 {
		t.Errorf("%d get calls; validation must not reach DSM", n)
	}
}

// A DSM that reports no schedule reads it as null, and a change to part of a
// schedule is refused, since DSM takes a schedule only whole; nothing is sent.
func TestDSMUpdateNoSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(settingAPI, "schedule", nil)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, "notify"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(res, "schedule_hour"),
					resource.TestCheckNoResourceAttr(res, "schedule_days.#"),
				),
			},
			{
				Config:      acctest.FakeConfig(f, `resource "synology_dsm_update" "test" { schedule_hour = 5 }`),
				ExpectError: regexp.MustCompile(`DSM reports no update schedule`),
			},
		},
	})

	if n := f.Calls(settingAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a partial schedule must never be sent", n)
	}
}

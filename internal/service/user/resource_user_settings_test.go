package user_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// dsmUserHas checks a user's field in the fake.
func dsmUserHas(f *dsmfake.Fake, name, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		u := f.User(name)
		if u == nil {
			return fmt.Errorf("user %s is gone", name)
		}

		if fmt.Sprint(u[key]) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s of %s = %v, want %v", key, name, u[key], want)
		}

		return nil
	}
}

func settingsUser(f *dsmfake.Fake, extra string) string {
	return userConfig(f, `
  name                = "tfacc-flags"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`+extra)
}

// unknownUser is the test user with one account setting set from a
// terraform_data output, known only at apply.
func unknownUser(f *dsmfake.Fake, attribute, value string) string {
	return acctest.FakeConfig(f, `
resource "terraform_data" "late" {
  input = `+value+`
}

resource "synology_user" "test" {
  name                = "tfacc-flags"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
  `+attribute+` = terraform_data.late.output
}
`)
}

// The account settings: disabled and expiration_date share DSM's expired
// value, and each setting is managed only while configured.
func TestUserAccountSettings(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             userGone(f, "tfacc-flags"),
		Steps: []resource.TestStep{
			{
				// Created disabled: the date is planned empty.
				Config: settingsUser(f, `  disabled = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "true"),
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", ""),
					resource.TestCheckResourceAttr("synology_user.test", "cannot_change_password", "false"),
					resource.TestCheckResourceAttr("synology_user.test", "password_never_expires", "true"),
					dsmUserHas(f, "tfacc-flags", "expired", "now"),
					lastSetSends(f, "expired", false),
				),
			},
			{
				// A date enables the account.
				Config: settingsUser(f, `  expiration_date = "2031-01-05"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue("synology_user.test", tfjsonpath.New("disabled"), knownvalue.Bool(false)),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "false"),
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", "2031-01-05"),
					dsmUserHas(f, "tfacc-flags", "expired", "2031/1/5"),
				),
			},
			{
				// DSM stores dates past the end of its own date picker,
				// 2038-01-19.
				Config: settingsUser(f, `  expiration_date = "2040-01-01"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "false"),
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", "2040-01-01"),
					dsmUserHas(f, "tfacc-flags", "expired", "2040/1/1"),
				),
			},
			{
				Config: settingsUser(f, `
  disabled               = false
  expiration_date        = ""
  cannot_change_password = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", ""),
					resource.TestCheckResourceAttr("synology_user.test", "cannot_change_password", "true"),
					dsmUserHas(f, "tfacc-flags", "expired", "normal"),
					dsmUserHas(f, "tfacc-flags", "cannot_chg_passwd", true),
					lastSetSends(f, "expired", true),
					lastSetSends(f, "cannot_chg_passwd", true),
					lastSetSends(f, "passwd_never_expire", false),
				),
			},
			{
				// Unset settings are not managed: a change in DSM shows in
				// state and plans nothing.
				PreConfig: func() { f.SetUserFlag("tfacc-flags", "expired", "now") },
				Config:    settingsUser(f, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "true"),
					resource.TestCheckResourceAttr("synology_user.test", "cannot_change_password", "true"),
				),
			},
			{
				// A configured setting that drifted is written back, and only
				// it.
				Config: settingsUser(f, `  disabled = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmUserHas(f, "tfacc-flags", "expired", "normal"),
					dsmUserHas(f, "tfacc-flags", "cannot_chg_passwd", true),
					lastSetSends(f, "cannot_chg_passwd", false),
				),
			},
			{
				ResourceName:            "synology_user.test",
				ImportState:             true,
				ImportStateId:           "tfacc-flags",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password_wo_version", "deletion_protection"},
			},
		},
	})
}

// An expiration_date known only at apply on an account state shows
// disabled: the plan cannot know disabled either (a date enables the
// account), so the apply converges instead of producing an inconsistent
// final plan.
func TestUserUnknownExpirationDateAfterDisabled(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: settingsUser(f, `  disabled = true`),
				Check:  dsmUserHas(f, "tfacc-flags", "expired", "now"),
			},
			{
				Config: unknownUser(f, "expiration_date", `"2031-01-05"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "false"),
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", "2031-01-05"),
					dsmUserHas(f, "tfacc-flags", "expired", "2031/1/5"),
				),
			},
		},
	})
}

// The other way round: disabled known only at apply on an account state
// shows with an expiry date; disabling it clears the date.
func TestUserUnknownDisabledAfterDate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: settingsUser(f, `  expiration_date = "2031-01-05"`),
				Check:  dsmUserHas(f, "tfacc-flags", "expired", "2031/1/5"),
			},
			{
				Config: unknownUser(f, "disabled", "true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "true"),
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", ""),
					dsmUserHas(f, "tfacc-flags", "expired", "now"),
				),
			},
		},
	})
}

func TestUserAccountSettingsValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	cases := map[string]struct {
		extra string
		want  string
	}{
		"disabled with a date": {"  disabled = true\n  expiration_date = \"2031-01-05\"", `disabled and expiration_date conflict`},
		"not a date":           {`  expiration_date = "2031-13-05"`, `Invalid expiration_date`},
		"dashes DSM ignores":   {`  expiration_date = "2031/1/5"`, `Invalid expiration_date`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      settingsUser(f, tc.extra),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}

	// Subtests run in parallel after this function returns.
	t.Cleanup(func() {
		if f.Calls("SYNO.Core.User.create") != 0 {
			t.Error("a create was sent for an invalid configuration")
		}
	})
}

// DSM keeps passwd_never_expire true while password expiry is off, so false
// is refused at plan time then, and written once expiry is on.
func TestUserPasswordNeverExpires(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             userGone(f, "tfacc-flags"),
		Steps: []resource.TestStep{
			{
				Config: settingsUser(f, `  password_never_expires = true`),
				Check:  dsmUserHas(f, "tfacc-flags", "passwd_never_expire", true),
			},
			{
				Config:      settingsUser(f, `  password_never_expires = false`),
				ExpectError: regexp.MustCompile(`DSM keeps password_never_expires true while password expiry is off`),
			},
			{
				PreConfig: func() { f.SetPasswordExpiry(true) },
				Config:    settingsUser(f, `  password_never_expires = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "password_never_expires", "false"),
					dsmUserHas(f, "tfacc-flags", "passwd_never_expire", false),
				),
			},
		},
	})
}

// DSM answers success to an expired value it does not store; the read-back
// catches it.
func TestUserAccountSettingIgnoredByDSM(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: settingsUser(f, ``)},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.User.set") },
				Config:      settingsUser(f, `  disabled = true`),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{
				// State kept what DSM shows, so the next apply writes again.
				Config: settingsUser(f, `  disabled = true`),
				Check:  dsmUserHas(f, "tfacc-flags", "expired", "now"),
			},
		},
	})
}

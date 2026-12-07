package user_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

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

// priorNull fails unless the plan's prior state holds address with attribute
// null.
type priorNull struct{ address, attribute string }

func (p priorNull) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	if req.Plan.PriorState == nil || req.Plan.PriorState.Values == nil || req.Plan.PriorState.Values.RootModule == nil {
		resp.Error = fmt.Errorf("the plan has no prior state")
		return
	}

	for _, r := range req.Plan.PriorState.Values.RootModule.Resources {
		if r.Address == p.address {
			if v := r.AttributeValues[p.attribute]; v != nil {
				resp.Error = fmt.Errorf("%s.%s is %v in state, want null", p.address, p.attribute, v)
			}

			return
		}
	}

	resp.Error = fmt.Errorf("%s is not in state", p.address)
}

// A create whose reply was lost carried the password, but returned an
// error: the user is saved tainted without a password version, so an
// untainted user gets its password again.
func TestUserLostReplyKeepsNoVersion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	cfg := userConfig(f, `
  name                = "tfacc-lost"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.User.create", 117) },
				Config:      cfg,
				ExpectError: regexp.MustCompile(`DSM user created, but the reply was lost`),
			},
			{
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{priorNull{"synology_user.test", "password_wo_version"}},
				},
			},
		},
	})
}

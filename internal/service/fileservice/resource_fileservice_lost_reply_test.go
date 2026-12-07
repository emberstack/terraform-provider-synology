package fileservice_test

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
// error: the account is saved tainted without a password version, so an
// untainted account gets its password again.
func TestRsyncAccountLostReplyKeepsNoVersion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)
	f.FailAfterOnce(apiAccount+".create", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      accountConfig(f, "tfacc-r", 1),
				ExpectError: regexp.MustCompile(`created, but the reply was lost`),
			},
			{
				Config:             accountConfig(f, "tfacc-r", 1),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{priorNull{accountAddress, "password_wo_version"}},
				},
			},
		},
	})
}

package acctest

import (
	"context"

	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// BetweenPlanAndApply is a PreApply plan check that runs once the plan is made
// and before it is applied: to change the fake DSM as somebody else would
// between a saved plan and its apply, or to set a hook for the apply's calls
// only.
type BetweenPlanAndApply func()

// CheckPlan implements plancheck.PlanCheck.
func (f BetweenPlanAndApply) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	f()
}

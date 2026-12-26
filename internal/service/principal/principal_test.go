package principal_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/service/principal"
)

// State written before principal_id existed holds it null until a refresh
// binds it. An update planned without a refresh (-refresh=false) must leave
// it unknown: the apply writes the ID, and a planned null would make
// Terraform report an inconsistent result. A known ID is kept.
func TestIDAttributeFromNullState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := principal.IDAttribute("roles")
	s := schema.Schema{Attributes: map[string]schema.Attribute{"principal_id": a}}

	for state, want := range map[types.Int64]types.Int64{types.Int64Null(): types.Int64Unknown(), types.Int64Value(1100): types.Int64Value(1100)} {
		req := planmodifier.Int64Request{
			Path: path.Root("principal_id"),
			// The prior state exists; only the attribute is missing.
			State:       tfsdk.State{Schema: s, Raw: tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})},
			StateValue:  state,
			PlanValue:   types.Int64Unknown(),
			ConfigValue: types.Int64Null(),
		}
		resp := planmodifier.Int64Response{PlanValue: req.PlanValue}

		for _, m := range a.PlanModifiers {
			m.PlanModifyInt64(ctx, req, &resp)
		}

		if !resp.PlanValue.Equal(want) {
			t.Errorf("state principal_id %v plans %v, want %v", state, resp.PlanValue, want)
		}
	}
}

func TestReplaced(t *testing.T) {
	t.Parallel()

	p := principal.Principal{Type: principal.TypeGroup, Name: "tfacc-g", ID: 65537}

	for state, want := range map[types.Int64]bool{
		types.Int64Null(): false, types.Int64Unknown(): false, types.Int64Value(65537): false, types.Int64Value(65600): true,
	} {
		if got := p.Replaced(state); got != want {
			t.Errorf("state %v: replaced = %v, want %v", state, got, want)
		}
	}

	state := types.Int64Value(65600)

	for want, d := range map[string]diag.Diagnostic{
		`the old one's roles. Terraform forgets the old roles, and the next plan shows creating the configured roles for the new group.`:                             p.ForgottenWarning(state, "roles"),
		`The provider will not give the new group the roles planned for the old one.`:                                                                                p.ChangedAfterPlanError(state, "roles"),
		`DSM's group "tfacc-g" has gid 65537, but state has 65600: it was deleted and created again outside Terraform, and DSM dropped the roles Terraform managed.`: p.LeftAloneWarning(state, "roles"),
	} {
		if d.Summary() != "Group was replaced outside Terraform" || !strings.Contains(d.Detail(), want) {
			t.Errorf("diagnostic %q: %q; want a detail with %q", d.Summary(), d.Detail(), want)
		}
	}
}

package delegation_test

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/service/delegation"
)

// State written before principal_id existed holds it null until a refresh
// binds it. An update planned without a refresh (-refresh=false) must leave
// it unknown: the apply writes the ID, and a planned null would make
// Terraform report an inconsistent result. A known ID is kept.
func TestDelegatedRolesPrincipalIDFromNullState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	var sr resource.SchemaResponse
	delegation.NewDelegatedRolesResource().Schema(ctx, resource.SchemaRequest{}, &sr)

	a, ok := sr.Schema.Attributes["principal_id"].(schema.Int64Attribute)
	if !ok {
		t.Fatal("principal_id is not an Int64Attribute")
	}

	for state, want := range map[types.Int64]types.Int64{types.Int64Null(): types.Int64Unknown(), types.Int64Value(1100): types.Int64Value(1100)} {
		req := planmodifier.Int64Request{
			Path: path.Root("principal_id"),
			// The prior state exists; only the attribute is missing.
			State:       tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})},
			StateValue:  state,
			PlanValue:   types.Int64Unknown(),
			ConfigValue: types.Int64Null(),
		}
		resp := planmodifier.Int64Response{PlanValue: req.PlanValue}

		for _, m := range a.Int64PlanModifiers() {
			m.PlanModifyInt64(ctx, req, &resp)
		}

		if !resp.PlanValue.Equal(want) {
			t.Errorf("state principal_id %v plans %v, want %v", state, resp.PlanValue, want)
		}
	}
}

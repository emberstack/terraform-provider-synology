package apppriv

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// modifyPlan runs ModifyPlan, without a client, for an update from state to
// plan, and returns the planned model.
func modifyPlan(t *testing.T, state, plan appPrivilegesResourceModel) appPrivilegesResourceModel {
	t.Helper()

	ctx := context.Background()
	r := &appPrivilegesResource{}

	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)

	null := tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: sr.Schema, Raw: null},
		Plan:   tfsdk.Plan{Schema: sr.Schema, Raw: null},
		State:  tfsdk.State{Schema: sr.Schema, Raw: null},
	}

	if d := req.State.Set(ctx, state); d.HasError() {
		t.Fatalf("state: %v", d)
	}

	if d := req.Plan.Set(ctx, plan); d.HasError() {
		t.Fatalf("plan: %v", d)
	}

	resp := resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: req.Plan.Raw.Copy()}}
	r.ModifyPlan(ctx, req, &resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
	}

	var out appPrivilegesResourceModel
	if d := resp.Plan.Get(ctx, &out); d.HasError() {
		t.Fatalf("planned: %v", d)
	}

	return out
}

func denyUser(access string) types.Map {
	return types.MapValueMust(ruleType, map[string]attr.Value{
		"tfacc-u": types.ObjectValueMust(ruleType.AttrTypes, map[string]attr.Value{
			"access": types.StringValue(access), "allow_ips": types.SetNull(types.StringType), "deny_ips": types.SetNull(types.StringType),
		}),
	})
}

// State written before user_ids and group_ids existed holds them null until
// a refresh binds them. A plan made without a refresh (-refresh=false) that
// keeps the principals must leave them unknown: every apply writes a map,
// and a planned null would make Terraform report an inconsistent result.
func TestModifyPlanKeepsNullIDsUnknown(t *testing.T) {
	t.Parallel()

	noGroups := types.MapValueMust(ruleType, map[string]attr.Value{})
	state := appPrivilegesResourceModel{
		ID: types.StringValue("SYNO.FTP"), AppID: types.StringValue("SYNO.FTP"), Users: denyUser("deny"), Groups: noGroups, Everyone: types.ObjectNull(ruleType.AttrTypes),
		UserIDs: types.MapNull(types.Int64Type), GroupIDs: types.MapNull(types.Int64Type),
	}
	plan := appPrivilegesResourceModel{
		ID: types.StringValue("SYNO.FTP"), AppID: types.StringValue("SYNO.FTP"), Users: denyUser("allow"), Groups: noGroups, Everyone: types.ObjectNull(ruleType.AttrTypes),
		UserIDs: types.MapUnknown(types.Int64Type), GroupIDs: types.MapUnknown(types.Int64Type),
	}

	got := modifyPlan(t, state, plan)
	if !got.UserIDs.IsUnknown() || !got.GroupIDs.IsUnknown() {
		t.Fatalf("planned user_ids %v and group_ids %v from null state; want both unknown", got.UserIDs, got.GroupIDs)
	}

	// Known IDs are kept while the principals stay the same.
	state.UserIDs = types.MapValueMust(types.Int64Type, map[string]attr.Value{"tfacc-u": types.Int64Value(1100)})
	state.GroupIDs = types.MapValueMust(types.Int64Type, map[string]attr.Value{})

	got = modifyPlan(t, state, plan)
	if !got.UserIDs.Equal(state.UserIDs) || !got.GroupIDs.Equal(state.GroupIDs) {
		t.Fatalf("planned user_ids %v and group_ids %v; want the state's %v and %v", got.UserIDs, got.GroupIDs, state.UserIDs, state.GroupIDs)
	}
}

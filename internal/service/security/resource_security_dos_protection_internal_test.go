package security

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// dosValue is a DoS protection object with adapters, or with them unknown
// for nil.
func dosValue(t *testing.T, r *dosResource, adapters map[string]bool) tftypes.Value {
	t.Helper()

	var s resource.SchemaResponse

	r.Schema(context.Background(), resource.SchemaRequest{}, &s)
	typ := s.Schema.Type().TerraformType(context.Background())

	mapType := tftypes.Map{ElementType: tftypes.Bool}
	m := tftypes.NewValue(mapType, tftypes.UnknownValue)

	if adapters != nil {
		elems := map[string]tftypes.Value{}
		for k, v := range adapters {
			elems[k] = tftypes.NewValue(tftypes.Bool, v)
		}

		m = tftypes.NewValue(mapType, elems)
	}

	return tftypes.NewValue(typ, map[string]tftypes.Value{
		"id":       tftypes.NewValue(tftypes.String, dosGroup),
		"adapters": m,
	})
}

// The plan warns when it turns DoS protection on for an interface, before
// anything is written.
func TestDoSProtectionPlanWarns(t *testing.T) {
	t.Parallel()

	r := &dosResource{}

	var s resource.SchemaResponse

	r.Schema(context.Background(), resource.SchemaRequest{}, &s)

	plan := func(state, planned map[string]bool, create bool) []string {
		req := resource.ModifyPlanRequest{
			Plan:  tfsdk.Plan{Schema: s.Schema, Raw: dosValue(t, r, planned)},
			State: tfsdk.State{Schema: s.Schema, Raw: tftypes.NewValue(s.Schema.Type().TerraformType(context.Background()), nil)},
		}

		if !create {
			req.State.Raw = dosValue(t, r, state)
		}

		resp := resource.ModifyPlanResponse{Plan: req.Plan}
		r.ModifyPlan(context.Background(), req, &resp)

		if resp.Diagnostics.HasError() {
			t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
		}

		var out []string
		for _, d := range resp.Diagnostics.Warnings() {
			out = append(out, d.Detail())
		}

		return out
	}

	for _, tc := range []struct {
		name           string
		state, planned map[string]bool
		create         bool
		want           string
	}{
		{"turned on", map[string]bool{"eth0": false, "pppoe": false}, map[string]bool{"eth0": true, "pppoe": false}, false, `"eth0"`},
		{"created on", nil, map[string]bool{"eth0": true}, true, `"eth0"`},
		{"already on", map[string]bool{"eth0": true}, map[string]bool{"eth0": true}, false, ""},
		{"turned off", map[string]bool{"eth0": true}, map[string]bool{"eth0": false}, false, ""},
		{"unknown", map[string]bool{"eth0": false}, nil, false, ""},
	} {
		got := plan(tc.state, tc.planned, tc.create)

		switch {
		case tc.want == "" && len(got) > 0:
			t.Errorf("%s: warned %v", tc.name, got)
		case tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)):
			t.Errorf("%s: warnings %v, want one naming %s", tc.name, got, tc.want)
		}
	}
}

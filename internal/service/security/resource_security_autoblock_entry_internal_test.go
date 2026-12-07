package security

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// The apply checks the provider's own address again, and the plan warns when
// DSM does not show it.
func TestAutoBlockEntryOwnAddress(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	r := &autoBlockEntryResource{data: &kit.ProviderData{Client: c}}

	for _, tc := range []struct {
		session, address string
		warn             bool
		errors, warnings int
	}{
		{"203.0.113.9", "203.0.113.9", false, 1, 0},
		{"::ffff:203.0.113.9", "203.0.113.9", false, 1, 0},
		// An IPv4-mapped IPv6 address is canonical too, and is the same
		// address.
		{"203.0.113.9", "::ffff:203.0.113.9", false, 1, 0},
		{"2001:db8::7", "2001:db8::7", true, 1, 0},
		{"203.0.113.9", "203.0.113.10", true, 0, 0},
		{"", "203.0.113.9", true, 0, 1},
		{"", "203.0.113.9", false, 0, 0},
		{"a-host-name", "203.0.113.9", true, 0, 1},
	} {
		f.SetSessionAddress(tc.session)

		var diags diag.Diagnostics

		r.checkOwnAddress(context.Background(), tc.address, tc.warn, &diags)

		if diags.ErrorsCount() != tc.errors || diags.WarningsCount() != tc.warnings {
			t.Errorf("session from %q, block of %q (warn %v): %d errors and %d warnings, want %d and %d: %v",
				tc.session, tc.address, tc.warn, diags.ErrorsCount(), diags.WarningsCount(), tc.errors, tc.warnings, diags)
		}
	}
}

// Create refuses a block of the provider's own address by itself, before
// writing: DSM's list of connections may show the address only after the
// plan, which then warned instead.
func TestAutoBlockEntryCreateRefusesOwnAddress(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	r := &autoBlockEntryResource{data: &kit.ProviderData{Client: c}}

	var s resource.SchemaResponse

	r.Schema(context.Background(), resource.SchemaRequest{}, &s)
	typ := s.Schema.Type().TerraformType(context.Background())

	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	plan := tftypes.NewValue(typ, map[string]tftypes.Value{
		"id":          unknown,
		"list":        tftypes.NewValue(tftypes.String, "deny"),
		"address":     tftypes.NewValue(tftypes.String, "203.0.113.9"),
		"expire_days": tftypes.NewValue(tftypes.Number, nil),
		"created_at":  unknown,
		"expires_at":  unknown,
	})

	f.SetSessionAddress("203.0.113.9")

	resp := resource.CreateResponse{State: tfsdk.State{Schema: s.Schema, Raw: tftypes.NewValue(typ, nil)}}
	r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s.Schema, Raw: plan}}, &resp)

	if errs := resp.Diagnostics.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Summary(), "provider's own address") {
		t.Errorf("Create answered %v, want the refusal of the provider's own address", resp.Diagnostics)
	}

	if n := f.Calls("SYNO.Core.Security.AutoBlock.Rules.create"); n != 0 {
		t.Errorf("%d Auto Block writes reached DSM", n)
	}

	if got := f.AutoBlockEntries("deny"); len(got) != 0 {
		t.Errorf("the block list holds %v", got)
	}

	if !resp.State.Raw.IsNull() {
		t.Errorf("Create saved %v", resp.State.Raw)
	}
}

// The plan refuses a block of the provider's own address, warns on every
// block when DSM does not show where the provider's account is signed in
// from, and never checks an allow entry: allowing the provider's own address
// is the usual guard against a lockout.
func TestAutoBlockEntryPlanChecksOwnAddress(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	r := &autoBlockEntryResource{data: &kit.ProviderData{Client: c}}

	var s resource.SchemaResponse

	r.Schema(context.Background(), resource.SchemaRequest{}, &s)
	typ := s.Schema.Type().TerraformType(context.Background())

	for _, tc := range []struct {
		name, session, list string
		address             tftypes.Value
		errors, warnings    int
	}{
		{"deny, no session address", "", "deny", tftypes.NewValue(tftypes.String, "203.0.113.9"), 0, 1},
		{"deny of the session address", "203.0.113.9", "deny", tftypes.NewValue(tftypes.String, "203.0.113.9"), 1, 0},
		{"deny of a subnet holding it", "203.0.113.9", "deny", tftypes.NewValue(tftypes.String, "203.0.113.0/24"), 1, 0},
		{"deny of another address", "203.0.113.9", "deny", tftypes.NewValue(tftypes.String, "203.0.113.10"), 0, 0},
		{"allow of the session address", "203.0.113.9", "allow", tftypes.NewValue(tftypes.String, "203.0.113.9"), 0, 0},
		{"allow, no session address", "", "allow", tftypes.NewValue(tftypes.String, "203.0.113.9"), 0, 0},
		{"deny of an unknown address", "", "deny", tftypes.NewValue(tftypes.String, tftypes.UnknownValue), 0, 0},
	} {
		f.SetSessionAddress(tc.session)

		unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		plan := tfsdk.Plan{Schema: s.Schema, Raw: tftypes.NewValue(typ, map[string]tftypes.Value{
			"id":          unknown,
			"list":        tftypes.NewValue(tftypes.String, tc.list),
			"address":     tc.address,
			"expire_days": tftypes.NewValue(tftypes.Number, nil),
			"created_at":  unknown,
			"expires_at":  unknown,
		})}

		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{
			Plan:  plan,
			State: tfsdk.State{Schema: s.Schema, Raw: tftypes.NewValue(typ, nil)},
		}, &resp)

		d := resp.Diagnostics
		if d.ErrorsCount() != tc.errors || d.WarningsCount() != tc.warnings {
			t.Errorf("%s: %d errors and %d warnings, want %d and %d: %v", tc.name, d.ErrorsCount(), d.WarningsCount(), tc.errors, tc.warnings, d)
			continue
		}

		if tc.errors > 0 && d.Errors()[0].Summary() != "Block of the provider's own address" {
			t.Errorf("%s: refused with %q", tc.name, d.Errors()[0].Summary())
		}
	}
}

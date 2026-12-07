package security

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const autoBlockGroup = "autoblock"

var (
	_ resource.ResourceWithConfigure      = (*autoBlockResource)(nil)
	_ resource.ResourceWithIdentity       = (*autoBlockResource)(nil)
	_ resource.ResourceWithImportState    = (*autoBlockResource)(nil)
	_ resource.ResourceWithValidateConfig = (*autoBlockResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*autoBlockResource)(nil)
)

// NewSecurityAutoBlockResource returns the synology_security_autoblock
// resource.
func NewSecurityAutoBlockResource() resource.Resource {
	return &autoBlockResource{}
}

type autoBlockResource struct {
	data *kit.ProviderData
}

type autoBlockModel struct {
	ID            types.String `tfsdk:"id"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	Attempts      types.Int64  `tfsdk:"attempts"`
	WithinMinutes types.Int64  `tfsdk:"within_minutes"`
	ExpireDays    types.Int64  `tfsdk:"expire_days"`
}

func (r *autoBlockResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_autoblock"
}

func (r *autoBlockResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's Auto Block (Control Panel > Security > Protection): blocks an address after too many failed sign-ins. " +
			"DSM keeps the attempts, window and expiry only while Auto Block is on, so changing them needs `enabled = true`; " +
			"while it is off, DSM shows its defaults. " +
			"While it is on, failed sign-ins from the address Terraform connects from can block Terraform too; put that address " +
			"on the allow list with `synology_security_autoblock_entry`. " + kit.SettingsDescription(autoBlockGroup),
		Attributes: map[string]schema.Attribute{
			"id":             kit.SettingsIDAttribute(autoBlockGroup),
			"enabled":        boolSetting("Whether Auto Block is on."),
			"attempts":       intSetting("How many failed sign-ins block an address; at least 1."),
			"within_minutes": intSetting("The window, in minutes, in which `attempts` failed sign-ins block an address; at least 1."),
			"expire_days": intSetting("How many days a block lasts, 1 to 999; 0 keeps blocked addresses blocked until " +
				"they are removed from the block list."),
		},
	}
}

func (r *autoBlockResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(autoBlockGroup)
}

func (r *autoBlockResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// checkRange adds an attribute error when v is set and outside min..max.
func checkRange(d *diag.Diagnostics, name string, v types.Int64, minimum, maximum int64) {
	if known(v) && (v.ValueInt64() < minimum || v.ValueInt64() > maximum) {
		d.AddAttributeError(path.Root(name), "Invalid "+name, fmt.Sprintf("%s must be %d to %d.", name, minimum, maximum))
	}
}

func (r *autoBlockResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m autoBlockModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkRange(&resp.Diagnostics, "attempts", m.Attempts, 1, 99999)
	checkRange(&resp.Diagnostics, "within_minutes", m.WithinMinutes, 1, 99999)
	checkRange(&resp.Diagnostics, "expire_days", m.ExpireDays, 0, 999)

	if known(m.Enabled) && !m.Enabled.ValueBool() {
		for name, v := range map[string]types.Int64{"attempts": m.Attempts, "within_minutes": m.WithinMinutes, "expire_days": m.ExpireDays} {
			if !v.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(name), name+" needs enabled = true",
					"DSM keeps "+name+" only while Auto Block is on, and ignores it otherwise; leave it unset with enabled = false.")
			}
		}
	}
}

// ModifyPlan plans what DSM shows once Auto Block is off: it then shows its
// default attempts, window and expiry, so the ones the configuration leaves
// unset are unknown until the apply reads them.
func (r *autoBlockResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var config, plan, state autoBlockModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !known(plan.Enabled) || plan.Enabled.ValueBool() || !known(state.Enabled) || !state.Enabled.ValueBool() {
		return
	}

	for name, v := range map[string]types.Int64{"attempts": config.Attempts, "within_minutes": config.WithinMinutes, "expire_days": config.ExpireDays} {
		if v.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), types.Int64Unknown())...)
		}
	}
}

func autoBlockState(s dsmsecurity.AutoBlock) autoBlockModel {
	return autoBlockModel{
		ID:            types.StringValue(autoBlockGroup),
		Enabled:       types.BoolPointerValue(s.Enabled),
		Attempts:      types.Int64PointerValue(s.Attempts),
		WithinMinutes: types.Int64PointerValue(s.WithinMinutes),
		ExpireDays:    types.Int64PointerValue(s.ExpireDays),
	}
}

func (r *autoBlockResource) apply(ctx context.Context, config autoBlockModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client
	want := dsmsecurity.AutoBlock{
		Enabled: boolPtr(config.Enabled), Attempts: int64Ptr(config.Attempts),
		WithinMinutes: int64Ptr(config.WithinMinutes), ExpireDays: int64Ptr(config.ExpireDays),
	}

	s, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmsecurity.AutoBlock]{
		Kind:   "Auto Block settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, autoBlockGroup) },
		Read:   func(ctx context.Context) (dsmsecurity.AutoBlock, error) { return dsmsecurity.GetAutoBlock(ctx, c) },
		Write: func(ctx context.Context, cur dsmsecurity.AutoBlock) (bool, error) {
			if !differs(want.Enabled, cur.Enabled) && !differs(want.Attempts, cur.Attempts) &&
				!differs(want.WithinMinutes, cur.WithinMinutes) && !differs(want.ExpireDays, cur.ExpireDays) {
				return false, nil
			}

			on := want.Enabled != nil && *want.Enabled || want.Enabled == nil && cur.Enabled != nil && *cur.Enabled
			if !on && (differs(want.Attempts, cur.Attempts) || differs(want.WithinMinutes, cur.WithinMinutes) || differs(want.ExpireDays, cur.ExpireDays)) {
				return true, kit.Problemf("DSM keeps attempts, within_minutes and expire_days only while Auto Block is on; configure enabled = true to change them")
			}

			// DSM wants every setting in one write: DSM's own, with the
			// configured ones in their place.
			w := cur
			for _, f := range []struct{ to, from **int64 }{
				{&w.Attempts, &want.Attempts}, {&w.WithinMinutes, &want.WithinMinutes}, {&w.ExpireDays, &want.ExpireDays},
			} {
				if *f.from != nil {
					*f.to = *f.from
				}
			}

			if want.Enabled != nil {
				w.Enabled = want.Enabled
			}

			return true, dsmsecurity.SetAutoBlock(ctx, c, w)
		},
		Shows: func(s dsmsecurity.AutoBlock) bool {
			return !differs(want.Enabled, s.Enabled) && !differs(want.Attempts, s.Attempts) &&
				!differs(want.WithinMinutes, s.WithinMinutes) && !differs(want.ExpireDays, s.ExpireDays)
		},
	})
	if !ok {
		return
	}

	m := autoBlockState(s)
	diags.Append(state.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, identity, autoBlockGroup, diags)
}

func (r *autoBlockResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config autoBlockModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *autoBlockResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	s, err := dsmsecurity.GetAutoBlock(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Auto Block settings", err)
		return
	}

	m := autoBlockState(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, autoBlockGroup, &resp.Diagnostics)
}

func (r *autoBlockResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config autoBlockModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *autoBlockResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *autoBlockResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, autoBlockGroup, req, resp)
}

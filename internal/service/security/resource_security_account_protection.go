package security

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const accountProtectionGroup = "account_protection"

var (
	_ resource.ResourceWithConfigure      = (*accountProtectionResource)(nil)
	_ resource.ResourceWithIdentity       = (*accountProtectionResource)(nil)
	_ resource.ResourceWithImportState    = (*accountProtectionResource)(nil)
	_ resource.ResourceWithValidateConfig = (*accountProtectionResource)(nil)
)

// NewSecurityAccountProtectionResource returns the
// synology_security_account_protection resource.
func NewSecurityAccountProtectionResource() resource.Resource {
	return &accountProtectionResource{}
}

type accountProtectionResource struct {
	data *kit.ProviderData
}

type accountProtectionModel struct {
	ID                     types.String `tfsdk:"id"`
	Enabled                types.Bool   `tfsdk:"enabled"`
	UntrustedAttempts      types.Int64  `tfsdk:"untrusted_attempts"`
	UntrustedWithinMinutes types.Int64  `tfsdk:"untrusted_within_minutes"`
	UntrustedLockMinutes   types.Int64  `tfsdk:"untrusted_lock_minutes"`
	TrustedAttempts        types.Int64  `tfsdk:"trusted_attempts"`
	TrustedWithinMinutes   types.Int64  `tfsdk:"trusted_within_minutes"`
	TrustedLockMinutes     types.Int64  `tfsdk:"trusted_lock_minutes"`
}

func (r *accountProtectionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_account_protection"
}

func (r *accountProtectionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's Account Protection (Control Panel > Security > Account): locks an account out of a client after too " +
			"many failed sign-ins, with separate limits for untrusted clients and for trusted ones (clients that signed in " +
			"before). While it is on, failed sign-ins of the account Terraform uses can lock Terraform out. " +
			kit.SettingsDescription(accountProtectionGroup),
		Attributes: map[string]schema.Attribute{
			"id":                       kit.SettingsIDAttribute(accountProtectionGroup),
			"enabled":                  boolSetting("Whether Account Protection is on."),
			"untrusted_attempts":       intSetting("Failed sign-ins from an untrusted client that lock the account out of it, 1 to 999."),
			"untrusted_within_minutes": intSetting("The window, in minutes, for `untrusted_attempts`, 1 to 999."),
			"untrusted_lock_minutes":   intSetting("How long an untrusted client stays locked out, in minutes, 0 to 999."),
			"trusted_attempts":         intSetting("Failed sign-ins from a trusted client that lock the account out of it, 1 to 999."),
			"trusted_within_minutes":   intSetting("The window, in minutes, for `trusted_attempts`, 1 to 999."),
			"trusted_lock_minutes":     intSetting("How long a trusted client stays locked out, in minutes, 0 to 999."),
		},
	}
}

func (r *accountProtectionResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(accountProtectionGroup)
}

func (r *accountProtectionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *accountProtectionResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m accountProtectionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	d := &resp.Diagnostics
	checkRange(d, "untrusted_attempts", m.UntrustedAttempts, 1, 999)
	checkRange(d, "untrusted_within_minutes", m.UntrustedWithinMinutes, 1, 999)
	checkRange(d, "untrusted_lock_minutes", m.UntrustedLockMinutes, 0, 999)
	checkRange(d, "trusted_attempts", m.TrustedAttempts, 1, 999)
	checkRange(d, "trusted_within_minutes", m.TrustedWithinMinutes, 1, 999)
	checkRange(d, "trusted_lock_minutes", m.TrustedLockMinutes, 0, 999)
}

func accountProtectionState(s dsmsecurity.AccountProtection) accountProtectionModel {
	return accountProtectionModel{
		ID:                     types.StringValue(accountProtectionGroup),
		Enabled:                types.BoolPointerValue(s.Enabled),
		UntrustedAttempts:      types.Int64PointerValue(s.UntrustedAttempts),
		UntrustedWithinMinutes: types.Int64PointerValue(s.UntrustedWithin),
		UntrustedLockMinutes:   types.Int64PointerValue(s.UntrustedLockMinutes),
		TrustedAttempts:        types.Int64PointerValue(s.TrustedAttempts),
		TrustedWithinMinutes:   types.Int64PointerValue(s.TrustedWithin),
		TrustedLockMinutes:     types.Int64PointerValue(s.TrustedLockMinutes),
	}
}

// accountProtectionFields pairs each configured value with DSM's.
func accountProtectionFields(want, have *dsmsecurity.AccountProtection) [][2]**int64 {
	return [][2]**int64{
		{&want.UntrustedAttempts, &have.UntrustedAttempts}, {&want.UntrustedWithin, &have.UntrustedWithin},
		{&want.UntrustedLockMinutes, &have.UntrustedLockMinutes}, {&want.TrustedAttempts, &have.TrustedAttempts},
		{&want.TrustedWithin, &have.TrustedWithin}, {&want.TrustedLockMinutes, &have.TrustedLockMinutes},
	}
}

func accountProtectionShows(want, have dsmsecurity.AccountProtection) bool {
	if differs(want.Enabled, have.Enabled) {
		return false
	}

	for _, f := range accountProtectionFields(&want, &have) {
		if differs(*f[0], *f[1]) {
			return false
		}
	}

	return true
}

func (r *accountProtectionResource) apply(ctx context.Context, config accountProtectionModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client
	want := dsmsecurity.AccountProtection{
		Enabled:              boolPtr(config.Enabled),
		UntrustedAttempts:    int64Ptr(config.UntrustedAttempts),
		UntrustedWithin:      int64Ptr(config.UntrustedWithinMinutes),
		UntrustedLockMinutes: int64Ptr(config.UntrustedLockMinutes),
		TrustedAttempts:      int64Ptr(config.TrustedAttempts),
		TrustedWithin:        int64Ptr(config.TrustedWithinMinutes),
		TrustedLockMinutes:   int64Ptr(config.TrustedLockMinutes),
	}

	s, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmsecurity.AccountProtection]{
		Kind:   "Account Protection settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, accountProtectionGroup) },
		Read: func(ctx context.Context) (dsmsecurity.AccountProtection, error) {
			return dsmsecurity.GetAccountProtection(ctx, c)
		},
		Write: func(ctx context.Context, cur dsmsecurity.AccountProtection) (bool, error) {
			var w dsmsecurity.AccountProtection

			changed := false

			if differs(want.Enabled, cur.Enabled) {
				w.Enabled, changed = want.Enabled, true
			}

			wantFields, writeFields := accountProtectionFields(&want, &cur), accountProtectionFields(&w, &cur)
			for i, f := range wantFields {
				if differs(*f[0], *f[1]) {
					*writeFields[i][0], changed = *f[0], true
				}
			}

			if !changed {
				return false, nil
			}

			return true, dsmsecurity.SetAccountProtection(ctx, c, w)
		},
		Shows: func(s dsmsecurity.AccountProtection) bool { return accountProtectionShows(want, s) },
	})
	if !ok {
		return
	}

	m := accountProtectionState(s)
	diags.Append(state.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, identity, accountProtectionGroup, diags)
}

func (r *accountProtectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config accountProtectionModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *accountProtectionResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	s, err := dsmsecurity.GetAccountProtection(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Account Protection settings", err)
		return
	}

	m := accountProtectionState(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, accountProtectionGroup, &resp.Diagnostics)
}

func (r *accountProtectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config accountProtectionModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *accountProtectionResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *accountProtectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, accountProtectionGroup, req, resp)
}

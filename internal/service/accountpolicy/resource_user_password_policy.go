// Package accountpolicy holds synology_user_password_policy and
// synology_username_policy: the password strength rules DSM applies to local
// accounts, and the user names it advises against.
package accountpolicy

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmaccountpolicy "github.com/emberstack/terraform-provider-synology/internal/dsm/accountpolicy"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// passwordPolicyGroup names the setting group: the resource's id, identity
// and import ID.
const passwordPolicyGroup = "password_policy"

// The lengths DSM's dialog offers.
const (
	minLength = 8
	maxLength = 127
)

var (
	_ resource.ResourceWithConfigure      = (*passwordPolicyResource)(nil)
	_ resource.ResourceWithImportState    = (*passwordPolicyResource)(nil)
	_ resource.ResourceWithIdentity       = (*passwordPolicyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*passwordPolicyResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*passwordPolicyResource)(nil)
)

// NewUserPasswordPolicyResource returns the synology_user_password_policy
// resource.
func NewUserPasswordPolicyResource() resource.Resource {
	return &passwordPolicyResource{}
}

type passwordPolicyResource struct {
	data *kit.ProviderData
}

type passwordPolicyModel struct {
	ID                      types.String `tfsdk:"id"`
	StrengthRulesEnabled    types.Bool   `tfsdk:"strength_rules_enabled"`
	ExcludeUsername         types.Bool   `tfsdk:"exclude_username"`
	RequireMixedCase        types.Bool   `tfsdk:"require_mixed_case"`
	RequireDigit            types.Bool   `tfsdk:"require_digit"`
	RequireSpecialCharacter types.Bool   `tfsdk:"require_special_character"`
	ExcludeCommonPasswords  types.Bool   `tfsdk:"exclude_common_passwords"`
	MinLengthEnabled        types.Bool   `tfsdk:"min_length_enabled"`
	MinLength               types.Int64  `tfsdk:"min_length"`
}

func (r *passwordPolicyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user_password_policy"
}

func rule(description string) schema.BoolAttribute {
	return schema.BoolAttribute{
		Description:   description + " Null while strength rules are off. Setting it needs `strength_rules_enabled = true`.",
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
	}
}

func (r *passwordPolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's password strength rules for local accounts (Control Panel > User & Group > Advanced > Password Settings). " +
			"They apply to passwords set afterwards, by `synology_user` too: a password that breaks them is refused. Changing " +
			"them never makes existing accounts change their passwords. Password history, expiry, reset by email and the " +
			"change-after-reset rule are not managed. " + kit.SettingsDescription(passwordPolicyGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(passwordPolicyGroup),
			"strength_rules_enabled": schema.BoolAttribute{
				Description:   "Whether passwords must meet the strength rules. Turning it on needs at least one rule. Turning it off clears every rule in DSM.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"exclude_username":          rule("Whether a password must not contain the user name."),
			"require_mixed_case":        rule("Whether a password needs upper and lower case letters."),
			"require_digit":             rule("Whether a password needs a digit."),
			"require_special_character": rule("Whether a password needs a special character."),
			"exclude_common_passwords":  rule("Whether common passwords are refused."),
			"min_length_enabled":        rule("Whether `min_length` applies."),
			"min_length": schema.Int64Attribute{
				Description: fmt.Sprintf("The minimum password length, from %d to %d, applied while `min_length_enabled` is true. Null while "+
					"strength rules are off. Setting it needs `strength_rules_enabled = true`.", minLength, maxLength),
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{kit.KeepUnset()},
			},
		},
	}
}

func (r *passwordPolicyResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(passwordPolicyGroup)
}

func (r *passwordPolicyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// rules lists the configured rule attributes, by name.
func rules(m passwordPolicyModel) map[string]types.Bool {
	return map[string]types.Bool{
		"exclude_username": m.ExcludeUsername, "require_mixed_case": m.RequireMixedCase, "require_digit": m.RequireDigit,
		"require_special_character": m.RequireSpecialCharacter, "exclude_common_passwords": m.ExcludeCommonPasswords,
		"min_length_enabled": m.MinLengthEnabled,
	}
}

func (r *passwordPolicyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config passwordPolicyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	enabled := config.StrengthRulesEnabled
	needsEnabled := func(attribute string) {
		if enabled.IsUnknown() || enabled.ValueBool() {
			return
		}

		resp.Diagnostics.AddAttributeError(path.Root(attribute), "Strength rules are not enabled",
			fmt.Sprintf("%s is a strength rule, which DSM keeps only while strength rules are on: set strength_rules_enabled = true.", attribute))
	}

	for attribute, v := range rules(config) {
		if !v.IsNull() {
			needsEnabled(attribute)
		}
	}

	if v := config.MinLength; !v.IsNull() {
		needsEnabled("min_length")

		if !v.IsUnknown() && (v.ValueInt64() < minLength || v.ValueInt64() > maxLength) {
			resp.Diagnostics.AddAttributeError(path.Root("min_length"), "Invalid min_length",
				fmt.Sprintf("min_length must be from %d to %d; got %d.", minLength, maxLength, v.ValueInt64()))
		}
	}
}

// ModifyPlan leaves the unset rules unknown when strength rules turn on or
// off: DSM then shows rules it did not show before, or clears them.
func (r *passwordPolicyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state, config passwordPolicyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || plan.StrengthRulesEnabled.Equal(state.StrengthRulesEnabled) {
		return
	}

	for attribute, v := range rules(config) {
		if v.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(attribute), types.BoolUnknown())...)
		}
	}

	if config.MinLength.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("min_length"), types.Int64Unknown())...)
	}
}

// merged is DSM's rules with the configured ones over them.
func merged(current dsmaccountpolicy.Strength, config passwordPolicyModel) dsmaccountpolicy.Strength {
	s := current

	set := func(dst *bool, v types.Bool) {
		if !v.IsNull() && !v.IsUnknown() {
			*dst = v.ValueBool()
		}
	}

	set(&s.Enabled, config.StrengthRulesEnabled)

	if !s.Enabled {
		return dsmaccountpolicy.Strength{}
	}

	// Rules turned on from off start from DSM's dialog defaults.
	if !current.Enabled && s.MinLength == 0 {
		s.MinLength = minLength
	}

	set(&s.ExcludeUsername, config.ExcludeUsername)
	set(&s.MixedCase, config.RequireMixedCase)
	set(&s.Digit, config.RequireDigit)
	set(&s.SpecialCharacter, config.RequireSpecialCharacter)
	set(&s.ExcludeCommon, config.ExcludeCommonPasswords)
	set(&s.MinLengthEnabled, config.MinLengthEnabled)

	if v := config.MinLength; !v.IsNull() && !v.IsUnknown() {
		s.MinLength = v.ValueInt64()
	}

	return s
}

// anyRule reports whether strength rules that are on hold a rule: DSM's
// dialog refuses strength rules without one.
func anyRule(s dsmaccountpolicy.Strength) bool {
	return s.ExcludeUsername || s.MixedCase || s.Digit || s.SpecialCharacter || s.ExcludeCommon || s.MinLengthEnabled || s.HistoryEnabled
}

func (r *passwordPolicyResource) apply(ctx context.Context, config passwordPolicyModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	var refused bool

	got, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmaccountpolicy.Strength]{
		Kind:   "password strength rules",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, "SYNO.Core.User.PasswordPolicy") },
		Read: func(ctx context.Context) (dsmaccountpolicy.Strength, error) {
			return dsmaccountpolicy.PasswordStrength(ctx, c)
		},
		Write: func(ctx context.Context, current dsmaccountpolicy.Strength) (bool, error) {
			want := merged(current, config)
			if want == current {
				return false, nil
			}

			if want.Enabled && !anyRule(want) {
				refused = true
				return false, nil
			}

			return true, dsmaccountpolicy.SetPasswordStrength(ctx, c, want)
		},
		Shows: func(s dsmaccountpolicy.Strength) bool { return merged(s, config) == s },
	})

	if refused {
		diags.AddError("Strength rules without a rule",
			"strength_rules_enabled = true needs at least one rule that is on, such as require_digit or min_length_enabled.")
	}

	if !ok {
		return
	}

	diags.Append(state.Set(ctx, toModel(got))...)
	kit.SetSettingsIdentity(ctx, identity, passwordPolicyGroup, diags)
}

// toModel is the state for DSM's rules: the rules are null while strength
// rules are off.
func toModel(s dsmaccountpolicy.Strength) passwordPolicyModel {
	m := passwordPolicyModel{
		ID:                      types.StringValue(passwordPolicyGroup),
		StrengthRulesEnabled:    types.BoolValue(s.Enabled),
		ExcludeUsername:         types.BoolNull(),
		RequireMixedCase:        types.BoolNull(),
		RequireDigit:            types.BoolNull(),
		RequireSpecialCharacter: types.BoolNull(),
		ExcludeCommonPasswords:  types.BoolNull(),
		MinLengthEnabled:        types.BoolNull(),
		MinLength:               types.Int64Null(),
	}

	if s.Enabled {
		m.ExcludeUsername = types.BoolValue(s.ExcludeUsername)
		m.RequireMixedCase = types.BoolValue(s.MixedCase)
		m.RequireDigit = types.BoolValue(s.Digit)
		m.RequireSpecialCharacter = types.BoolValue(s.SpecialCharacter)
		m.ExcludeCommonPasswords = types.BoolValue(s.ExcludeCommon)
		m.MinLengthEnabled = types.BoolValue(s.MinLengthEnabled)
		m.MinLength = types.Int64Value(s.MinLength)
	}

	return m
}

func (r *passwordPolicyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config passwordPolicyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *passwordPolicyResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	s, err := dsmaccountpolicy.PasswordStrength(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM password strength rules", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, toModel(s))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, passwordPolicyGroup, &resp.Diagnostics)
}

func (r *passwordPolicyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config passwordPolicyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete leaves DSM's settings as they are.
func (r *passwordPolicyResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *passwordPolicyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, passwordPolicyGroup, req, resp)
}

// Package user holds synology_user and synology_users: local DSM accounts.
package user

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*userResource)(nil)
	_ resource.ResourceWithImportState    = (*userResource)(nil)
	_ resource.ResourceWithIdentity       = (*userResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*userResource)(nil)
	_ resource.ResourceWithValidateConfig = (*userResource)(nil)
)

// NewUserResource returns the synology_user resource.
func NewUserResource() resource.Resource {
	return &userResource{}
}

type userResource struct {
	data *kit.ProviderData
}

type userResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	Description        types.String `tfsdk:"description"`
	Email              types.String `tfsdk:"email"`
	PasswordWO         types.String `tfsdk:"password_wo"`
	PasswordWOVersion  types.Int64  `tfsdk:"password_wo_version"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
	UID                types.Int64  `tfsdk:"uid"`

	Disabled             types.Bool   `tfsdk:"disabled"`
	ExpirationDate       types.String `tfsdk:"expiration_date"`
	CannotChangePassword types.Bool   `tfsdk:"cannot_change_password"`
	PasswordNeverExpires types.Bool   `tfsdk:"password_never_expires"`
}

type userIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *userResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (r *userResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A local DSM user (Control Panel > User & Group > User). The password is write-only: it never enters state or " +
			"plan, and is sent on create and whenever `password_wo_version` changes. Creating refuses a user that already exists " +
			"(import it instead), renaming is refused, `admin`, `guest` and the provider's own account are never deleted, and the " +
			"provider's own password is never changed, nor is its account disabled, expired or barred from changing its password. " +
			"The account settings `disabled`, `expiration_date`, `cannot_change_password` and `password_never_expires` are managed " +
			"only while configured; left unset, they show what DSM has. Group membership is managed by `synology_group_members`. " +
			"User, group and member writes are serialised within one provider process, because DSM refuses a user create that " +
			"overlaps another (code 3112); two Terraform processes that create users on one DSM at once can still meet it: run " +
			"the apply again.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The user name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "User name. Changing it is refused: replacing a user would drop every permission that names it, and can remove its home folder.",
				Required:    true,
			},
			"description": schema.StringAttribute{
				Description: "Description. Defaults to empty.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"email": schema.StringAttribute{
				Description: "Email address. Defaults to empty.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"password_wo": schema.StringAttribute{
				Description: "Password, write-only. Required to create the user, together with `password_wo_version`. Later changes are sent only when `password_wo_version` changes.",
				Optional:    true,
				WriteOnly:   true,
				Sensitive:   true,
			},
			"password_wo_version": schema.Int64Attribute{
				Description: "Version of `password_wo`. Change it to send the password again. Setting it on an imported user sends the password.",
				Optional:    true,
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to delete the user. Defaults to true, because DSM can remove a user's home folder along with the user.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"uid": schema.Int64Attribute{
				Description:   "User ID DSM assigned. The provider refuses to change or delete a user whose ID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"disabled": schema.BoolAttribute{
				Description: "Whether the account is disabled: it cannot sign in. DSM keeps this and `expiration_date` in one setting, so `disabled = true` " +
					"clears the expiry date, and setting a date enables the account. Left unset, it is not managed. Refused for the provider's own account.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"expiration_date": schema.StringAttribute{
				Description: "The date the account expires, as `YYYY-MM-DD`, from 2003-02-01 to 2038-01-19; from that date it cannot sign in. " +
					"An empty string means no expiry date. A date in the past expires the account at once. Cannot be combined with " +
					"`disabled = true`. Left unset, it is not managed. Refused for the provider's own account.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{expirationDateValidator{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"cannot_change_password": schema.BoolAttribute{
				Description:   "Whether the user is barred from changing their own password. Left unset, it is not managed. `true` is refused for the provider's own account.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"password_never_expires": schema.BoolAttribute{
				Description: "Whether the password is exempt from DSM's password expiry. DSM keeps it `true` for every account while password " +
					"expiry (Control Panel > User & Group > Advanced) is off, so `false` is refused then. Left unset, it is not managed. " +
					"`false` is refused for the provider's own account.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *userResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				Description:       "User name.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *userResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// ValidateConfig checks that password_wo and password_wo_version come
// together: a write-only value is only sent when its version changes.
func (r *userResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config userResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.Disabled.ValueBool() && config.ExpirationDate.ValueString() != "" {
		resp.Diagnostics.AddAttributeError(path.Root("expiration_date"), "disabled and expiration_date conflict",
			"DSM keeps both in one setting: a disabled account has no expiry date. Set expiration_date to \"\" or leave it unset while disabled = true.")
	}

	switch {
	case !config.PasswordWO.IsNull() && config.PasswordWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("password_wo_version"), "Missing password_wo_version",
			"Set password_wo_version together with password_wo, and change it whenever the password should be sent again.")
	case config.PasswordWO.IsNull() && !config.PasswordWOVersion.IsNull() && !config.PasswordWOVersion.IsUnknown():
		resp.Diagnostics.AddAttributeError(path.Root("password_wo_version"), "password_wo_version without password_wo",
			"password_wo_version only means something together with password_wo.")
	}
}

// protected reports whether name is an account the provider never deletes.
// Before the provider is configured only the built-ins are known.
func (r *userResource) protected(name string) bool {
	if r.data == nil || r.data.Client == nil {
		return dsmuser.BuiltIn[strings.ToLower(name)]
	}

	return dsmuser.Protected(r.data.Client, name)
}

// isSessionUser reports whether name is the account the provider signs in as.
func (r *userResource) isSessionUser(name string) bool {
	return r.data != nil && r.data.Client != nil && dsmuser.IsSessionUser(r.data.Client, name)
}

func (r *userResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		var state userResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}

		resp.Diagnostics.Append(deleteRefusal(state, r.protected(state.Name.ValueString()))...)

		return
	}

	var plan, config userResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	creating := req.State.Raw.IsNull()

	var state userResourceModel
	if !creating {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// disabled and expiration_date are one DSM setting: the configured one
	// decides the other.
	if coupleExpiry(&plan, config, creating) {
		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	}

	resp.Diagnostics.Append(sessionRefusal(plan.Name.ValueString(), config, r.isSessionUser(plan.Name.ValueString()))...)
	resp.Diagnostics.Append(r.neverExpiresRefusal(ctx, config, state, creating)...)

	if creating {
		if missingPassword(config.PasswordWO) {
			resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "A password is required to create a user",
				"Set password_wo to a non-empty value, for example from an ephemeral resource or a variable marked ephemeral.")
		}

		return
	}

	if !plan.Name.IsUnknown() && plan.Name.ValueString() != state.Name.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Renaming a user is not supported",
			fmt.Sprintf("Changing name from %q to %q would delete the user, with every permission that names it and possibly its home folder, and create another. "+
				"Rename it in DSM and import it under the new name, or declare a new resource.", state.Name.ValueString(), plan.Name.ValueString()))

		return
	}

	if rotates(plan, state) {
		resp.Diagnostics.Append(rotationRefusal(state.Name.ValueString(), config, r.isSessionUser(state.Name.ValueString()))...)
	}
}

// coupleExpiry plans the expiry setting the configuration leaves unset from
// the one it sets, and reports whether it changed the plan. A configured
// disabled = true has no expiry date; a configured date is not disabled. On
// create, an unset partner of a configured value takes DSM's default. While
// the configured one is known only at apply, so is its unset partner.
func coupleExpiry(plan *userResourceModel, config userResourceModel, creating bool) bool {
	disabledSet := !config.Disabled.IsNull() && !config.Disabled.IsUnknown()
	dateSet := !config.ExpirationDate.IsNull() && !config.ExpirationDate.IsUnknown()

	switch {
	case disabledSet && config.ExpirationDate.IsNull() && (config.Disabled.ValueBool() || creating):
		plan.ExpirationDate = types.StringValue("")
	case dateSet && config.Disabled.IsNull() && (config.ExpirationDate.ValueString() != "" || creating):
		plan.Disabled = types.BoolValue(false)
	case config.Disabled.IsUnknown() && config.ExpirationDate.IsNull():
		plan.ExpirationDate = types.StringUnknown()
	case config.ExpirationDate.IsUnknown() && config.Disabled.IsNull():
		plan.Disabled = types.BoolUnknown()
	default:
		return false
	}

	return true
}

// sessionRefusal returns an error for every configured account setting that
// would lock the provider's own account out or stop it from managing its
// password. Unset settings are not managed, so they never refuse.
func sessionRefusal(name string, config userResourceModel, sessionUser bool) diag.Diagnostics {
	var diags diag.Diagnostics

	if !sessionUser {
		return diags
	}

	refuse := func(attribute, what string) {
		diags.AddAttributeError(path.Root(attribute), "The provider's own account is never locked out",
			fmt.Sprintf("%q is the account the provider signs in with. %s would stop every later run; change it in DSM if you must.", name, what))
	}

	if config.Disabled.ValueBool() {
		refuse("disabled", "Disabling it")
	}

	if config.ExpirationDate.ValueString() != "" {
		refuse("expiration_date", "An expiry date")
	}

	if config.CannotChangePassword.ValueBool() {
		refuse("cannot_change_password", "Barring it from changing its password")
	}

	if !config.PasswordNeverExpires.IsNull() && !config.PasswordNeverExpires.IsUnknown() && !config.PasswordNeverExpires.ValueBool() {
		refuse("password_never_expires", "Letting its password expire")
	}

	return diags
}

// neverExpiresRefusal refuses a configured password_never_expires = false
// that DSM would not store: while password expiry is off, DSM keeps the
// setting true. It reads DSM only when the plan would change the value.
func (r *userResource) neverExpiresRefusal(ctx context.Context, config, state userResourceModel, creating bool) diag.Diagnostics {
	var diags diag.Diagnostics

	v := config.PasswordNeverExpires
	if v.IsNull() || v.IsUnknown() || v.ValueBool() || (!creating && !state.PasswordNeverExpires.IsNull() && !state.PasswordNeverExpires.ValueBool()) {
		return diags
	}

	if r.data == nil || r.data.Client == nil {
		return diags
	}

	enabled, err := dsmuser.PasswordExpiryEnabled(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&diags, "Reading DSM password expiry", err)
		return diags
	}

	if !enabled {
		diags.AddAttributeError(path.Root("password_never_expires"), "DSM keeps password_never_expires true while password expiry is off",
			"Password expiry is off (Control Panel > User & Group > Advanced), and DSM then keeps every account's password from expiring, "+
				"whatever it is sent. Leave password_never_expires unset or true, or turn password expiry on in DSM first.")
	}

	return diags
}

// observed is a user as DSM shows it: the list entry and get's fields.
type observed struct {
	user   dsmuser.User
	detail dsmuser.Detail
}

// findUser reads the user named exactly name: absence from the list, then
// the fields only get returns.
func findUser(ctx context.Context, c *client.Client, name string) (observed, bool, error) {
	u, found, err := dsmuser.Find(ctx, c, name)
	if err != nil || !found {
		return observed{}, found, err
	}

	d, err := dsmuser.Get(ctx, c, name)
	if err != nil {
		return observed{}, false, err
	}

	return observed{user: u, detail: d}, true, nil
}

// wanted is what a write must make DSM show: description and email always,
// and the account settings the configuration sets.
type wanted struct {
	description, email   string
	expired              *string
	cannotChangePassword *bool
	passwordNeverExpires *bool
}

// want builds the write the plan asks for. Account settings the
// configuration leaves unset are not sent.
func want(plan, config userResourceModel) wanted {
	w := wanted{description: plan.Description.ValueString(), email: plan.Email.ValueString()}

	if !config.Disabled.IsNull() || !config.ExpirationDate.IsNull() {
		expired := dsmuser.ExpiredNormal

		switch {
		case plan.Disabled.ValueBool():
			expired = dsmuser.ExpiredDisabled
		case plan.ExpirationDate.ValueString() != "":
			// ValidateConfig accepted the date.
			if v, err := dsmuser.ExpiredValue(plan.ExpirationDate.ValueString()); err == nil {
				expired = v
			}
		}

		w.expired = &expired
	}

	if !config.CannotChangePassword.IsNull() {
		v := plan.CannotChangePassword.ValueBool()
		w.cannotChangePassword = &v
	}

	if !config.PasswordNeverExpires.IsNull() {
		v := plan.PasswordNeverExpires.ValueBool()
		w.passwordNeverExpires = &v
	}

	return w
}

func (w wanted) flags() dsmuser.Flags {
	return dsmuser.Flags{Expired: w.expired, CannotChangePassword: w.cannotChangePassword, PasswordNeverExpires: w.passwordNeverExpires}
}

// shownBy reports whether DSM shows everything w asks for.
func (w wanted) shownBy(o observed) bool {
	u, d := o.user, o.detail

	same := func(want *bool, have *bool) bool { return want == nil || (have != nil && *have == *want) }

	return u.Description != nil && *u.Description == w.description && u.Email != nil && *u.Email == w.email &&
		(w.expired == nil || (u.Expired != nil && *u.Expired == *w.expired)) &&
		same(w.cannotChangePassword, d.CannotChangePassword) && same(w.passwordNeverExpires, u.PasswordNeverExpires)
}

func (r *userResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config userResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if missingPassword(config.PasswordWO) || config.PasswordWO.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "A password is required to create a user", "Set password_wo to a non-empty value.")
		return
	}

	c := r.data.Client
	name := plan.Name.ValueString()
	w := want(plan, config)

	// Checked again here: a value unknown at plan time is known now.
	if diags := sessionRefusal(name, config, r.isSessionUser(name)); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}

	_, exists, err := dsmuser.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM users before create", err)
		return
	}

	if exists {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "User already exists",
			fmt.Sprintf("DSM already has a local user named %q. The provider never adopts an existing user; import it with an import block instead.", name))
		return
	}

	if err := dsmuser.CreateWith(ctx, c, name, client.NewSecret(config.PasswordWO.ValueString()), w.description, w.email, w.flags()); err != nil {
		// A refusal created nothing of ours. Whatever might exist under this
		// name now belongs to someone else: report, never take over.
		if client.ErrorCode(err) == dsmuser.CodeExists {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "User already exists",
				fmt.Sprintf("A local user named %q appeared in DSM while this one was being created. The provider never adopts an existing user; import it with an import block instead.", name))
			return
		}

		if !client.OutcomeUnknown(err) {
			kit.AddError(&resp.Diagnostics, "Creating DSM user", err)
			return
		}

		// The outcome is unknown: read instead of sending the create again.
		o, found, readErr := findUser(ctx, c, name)
		if readErr == nil && found {
			// The write that carried the password returned an error, so no
			// version reaches state: if the user is untainted, the next
			// apply sends the password again.
			setUserState(ctx, &resp.State, resp.Identity, o, types.Int64Null(), plan.DeletionProtection, &resp.Diagnostics)
			kit.LostReply(&resp.Diagnostics, "user", name, plan.DeletionProtection.ValueBool())
		}

		kit.AddError(&resp.Diagnostics, "Creating DSM user", err)

		return
	}

	var created observed
	found := false
	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		o, ok, err := findUser(ctx, c, name)
		if ok {
			created, found = o, true
		}

		return ok && w.shownBy(o), err
	})

	if err != nil && !found {
		kit.CreatedUnread(&resp.Diagnostics, "user", name, err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("DSM accepted the create, but the user did not appear",
			fmt.Sprintf("No local user named exactly %q appeared. If DSM stored it under a different name, remove it in Control Panel > User & Group.", name))
		return
	}

	setUserState(ctx, &resp.State, resp.Identity, created, plan.PasswordWOVersion, plan.DeletionProtection, &resp.Diagnostics)

	if !converged {
		kit.NotStored(&resp.Diagnostics, "user", "description, email or account settings", plan.DeletionProtection.ValueBool())
	}
}

func (r *userResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	o, found, err := findUser(ctx, r.data.Client, state.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM user", err)
		return
	}

	if !found {
		// The framework wants an identity even for a removed resource.
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, userIdentityModel{Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)
		return
	}

	if replaced(state, o.user) {
		resp.Diagnostics.AddError("User was replaced outside Terraform", replacedDetail(state, o.user))
		return
	}

	// Import leaves deletion_protection null; an imported user is protected.
	protection := state.DeletionProtection
	if protection.IsNull() || protection.IsUnknown() {
		protection = types.BoolValue(true)
	}

	setUserState(ctx, &resp.State, resp.Identity, o, state.PasswordWOVersion, protection, &resp.Diagnostics)
}

func (r *userResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config userResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan:
	// a password that was never sent must not reach state as sent.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name := state.Name.ValueString()
	w := want(plan, config)

	if diags := sessionRefusal(name, config, r.isSessionUser(name)); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}

	rotate := rotates(plan, state)
	if rotate {
		if diags := rotationRefusal(name, config, r.isSessionUser(name)); diags.HasError() {
			resp.Diagnostics.Append(diags...)
			return
		}
	}

	current, found, err := findUser(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM user before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("User was deleted outside Terraform", fmt.Sprintf("DSM has no user named %q any more. Refresh, and Terraform plans to create it again.", name))
		return
	}

	if replaced(state, current.user) {
		resp.Diagnostics.AddError("User was replaced outside Terraform", replacedDetail(state, current.user))
		return
	}

	// Only deletion_protection or the version bookkeeping changed: DSM has
	// nothing to store.
	if !rotate && w.shownBy(current) {
		setUserState(ctx, &resp.State, resp.Identity, current, plan.PasswordWOVersion, plan.DeletionProtection, &resp.Diagnostics)
		return
	}

	var password client.Secret
	if rotate {
		password = client.NewSecret(config.PasswordWO.ValueString())
	}

	writeErr := dsmuser.SetWith(ctx, c, name, password, w.description, w.email, w.flags())

	var updated observed
	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM user",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			o, found, err := findUser(ctx, c, name)
			if found {
				updated = o
			}

			// A password cannot be read back: a failed write that carried
			// one never counts as done.
			return found && w.shownBy(o) && (!rotate || writeErr == nil), err
		},
		NotStored: "The description, email or account settings read back differently from the configuration.",
	})

	// The password cannot be read back. Its version reaches state only after
	// DSM acknowledged the write; otherwise the prior version stays and the
	// next apply sends the password again.
	version := plan.PasswordWOVersion
	if writeErr != nil {
		version = state.PasswordWOVersion

		if rotate {
			resp.Diagnostics.AddError("The password may not have changed",
				"DSM did not acknowledge the write that carried the new password. The prior password_wo_version is kept, so the next apply sends it again.")
		}
	}

	if updated.user.Name != nil {
		setUserState(ctx, &resp.State, resp.Identity, updated, version, plan.DeletionProtection, &resp.Diagnostics)
	}
}

func (r *userResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	if diags := deleteRefusal(state, r.protected(name)); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}

	current, found, err := dsmuser.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM user before delete", err)
		return
	}

	if !found {
		return
	}

	if replaced(state, current) {
		resp.Diagnostics.AddError("User was replaced outside Terraform", replacedDetail(state, current))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM user",
		Err:     dsmuser.Delete(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmuser.Find(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmuser.CodeDeleteNotFound },
		NotStored:   fmt.Sprintf("User %q is still listed.", name),
	})
}

func (r *userResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}

// deleteRefusal returns an error when the user must not be deleted.
func deleteRefusal(state userResourceModel, protected bool) diag.Diagnostics {
	var diags diag.Diagnostics

	name := state.Name.ValueString()

	switch {
	case protected:
		diags.AddError("This user is never deleted",
			fmt.Sprintf("%q is a built-in DSM account or the account the provider signs in with, so the provider does not delete it. "+
				"Remove it from Terraform with a removed block (lifecycle { destroy = false }) instead.", name))
	case state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool():
		diags.AddError("Deletion protection is on", kit.ProtectionDetail("user", name)+" DSM can remove a user's home folder along with the user.")
	}

	return diags
}

// rotates reports whether the plan sends the password again: a known,
// non-null version that differs from the one in state.
func rotates(plan, state userResourceModel) bool {
	v := plan.PasswordWOVersion
	if v.IsNull() || v.IsUnknown() {
		return false
	}

	return state.PasswordWOVersion.IsNull() || state.PasswordWOVersion.ValueInt64() != v.ValueInt64()
}

// rotationRefusal returns an error when a planned password change cannot be
// sent. An unknown password is left to apply time.
func rotationRefusal(name string, config userResourceModel, sessionUser bool) diag.Diagnostics {
	var diags diag.Diagnostics

	switch {
	case sessionUser:
		diags.AddAttributeError(path.Root("password_wo_version"), "The provider's own password is never changed",
			fmt.Sprintf("%q is the account the provider signs in with. Changing its password here would lock out every later run; change it in DSM and in the secret store together.", name))
	case missingPassword(config.PasswordWO):
		diags.AddAttributeError(path.Root("password_wo"), "password_wo_version changed, but password_wo is not set",
			"Set password_wo to the new, non-empty password, or restore password_wo_version.")
	}

	return diags
}

// missingPassword reports a password that is null or known to be empty. An
// unknown value is left to apply time.
func missingPassword(v types.String) bool {
	return v.IsNull() || (!v.IsUnknown() && v.ValueString() == "")
}

// replaced reports whether DSM's user carries a different uid from the one in
// state: same name, different account.
func replaced(state userResourceModel, u dsmuser.User) bool {
	return !state.UID.IsNull() && !state.UID.IsUnknown() && *u.UID != state.UID.ValueInt64()
}

func replacedDetail(state userResourceModel, u dsmuser.User) string {
	return kit.ReplacedDetail("user", state.Name.ValueString(), "uid", strconv.FormatInt(*u.UID, 10), strconv.FormatInt(state.UID.ValueInt64(), 10))
}

// setUserState writes the observed user to state and identity, with the
// password version and protection Terraform tracks itself. findUser only
// returns a user with its name and uid.
func setUserState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, o observed, version types.Int64, protection types.Bool, diags *diag.Diagnostics) {
	u := o.user

	description, email := "", ""
	if u.Description != nil {
		description = *u.Description
	}

	if u.Email != nil {
		email = *u.Email
	}

	disabled, date := expiryState(u.Expired)

	diags.Append(state.Set(ctx, userResourceModel{
		ID:                 types.StringValue(*u.Name),
		Name:               types.StringValue(*u.Name),
		Description:        types.StringValue(description),
		Email:              types.StringValue(email),
		PasswordWO:         types.StringNull(),
		PasswordWOVersion:  version,
		DeletionProtection: protection,
		UID:                types.Int64Value(*u.UID),

		Disabled:             disabled,
		ExpirationDate:       date,
		CannotChangePassword: types.BoolPointerValue(o.detail.CannotChangePassword),
		PasswordNeverExpires: types.BoolPointerValue(u.PasswordNeverExpires),
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, userIdentityModel{Name: types.StringValue(*u.Name)})...)
	}
}

// expiryState reads DSM's expired value as disabled and expiration_date. A
// value DSM did not return is null; one the provider cannot read is neither
// disabled nor a date.
func expiryState(expired *string) (types.Bool, types.String) {
	if expired == nil {
		return types.BoolNull(), types.StringNull()
	}

	return types.BoolValue(*expired == dsmuser.ExpiredDisabled), types.StringValue(dsmuser.ExpiryDate(*expired))
}

// The dates DSM's own date picker offers.
var (
	firstExpiryDate = time.Date(2003, 2, 1, 0, 0, 0, 0, time.UTC)
	lastExpiryDate  = time.Date(2038, 1, 19, 0, 0, 0, 0, time.UTC)
)

// expirationDateValidator accepts "" or a real date YYYY-MM-DD that DSM's
// date picker offers.
type expirationDateValidator struct{}

func (expirationDateValidator) Description(context.Context) string {
	return "an empty string, or a date YYYY-MM-DD from 2003-02-01 to 2038-01-19"
}

func (v expirationDateValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v expirationDateValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || req.ConfigValue.ValueString() == "" {
		return
	}

	d, err := time.Parse(dsmuser.ExpiryDateLayout, req.ConfigValue.ValueString())
	if err != nil || d.Before(firstExpiryDate) || d.After(lastExpiryDate) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid expiration_date",
			fmt.Sprintf("expiration_date must be %s; got %q.", v.Description(ctx), req.ConfigValue.ValueString()))
	}
}

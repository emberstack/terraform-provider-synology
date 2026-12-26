package fileservice

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const rsyncAccountKind = "rsync account"

// lockAccounts holds the lock of every rsync account write. DSM keeps the
// accounts in one list, and parallel writes to its other lists of local
// accounts were seen to fail (user create) or be lost (speed limits), so
// each create, set and delete holds the lock from its first read to its
// read-back. It serialises one provider process only.
func lockAccounts(c *client.Client) func() {
	return dsm.Serialize(c, dsmfileservice.APIRsyncAccount)
}

var (
	_ resource.ResourceWithConfigure      = (*fileServiceRsyncAccountResource)(nil)
	_ resource.ResourceWithImportState    = (*fileServiceRsyncAccountResource)(nil)
	_ resource.ResourceWithIdentity       = (*fileServiceRsyncAccountResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*fileServiceRsyncAccountResource)(nil)
	_ resource.ResourceWithValidateConfig = (*fileServiceRsyncAccountResource)(nil)
)

// NewFileServiceRsyncAccountResource returns the
// synology_fileservice_rsync_account resource.
func NewFileServiceRsyncAccountResource() resource.Resource {
	return &fileServiceRsyncAccountResource{}
}

type fileServiceRsyncAccountResource struct {
	data *kit.ProviderData
}

type fileServiceRsyncAccountResourceModel struct {
	ID                types.String `tfsdk:"id"`
	User              types.String `tfsdk:"user"`
	PasswordWO        types.String `tfsdk:"password_wo"`
	PasswordWOVersion types.Int64  `tfsdk:"password_wo_version"`
	Description       types.String `tfsdk:"description"`
	UID               types.Int64  `tfsdk:"uid"`
}

type fileServiceRsyncAccountIdentityModel struct {
	User types.String `tfsdk:"user"`
}

func (r *fileServiceRsyncAccountResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fileservice_rsync_account"
}

func (r *fileServiceRsyncAccountResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An rsync account (Control Panel > File Services > rsync > Edit rsync Account): a password a DSM user signs " +
			"in to the rsync service with, used while `synology_fileservice_rsync`'s `accounts_enabled` is on. The password is " +
			"write-only: it never enters state or plan, is sent on create and whenever `password_wo_version` changes, and cannot " +
			"be read back. Creating refuses an account that already exists (import it instead), and changing `user` is refused. " +
			"Destroying the resource removes the account; the DSM user stays. Deleting the DSM user deletes its account too.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The user's name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"user": schema.StringAttribute{
				Description: "The local DSM user the account belongs to; it must exist. Changing it is refused.",
				Required:    true,
			},
			"password_wo": schema.StringAttribute{
				Description: "The rsync password, write-only. DSM accepts an empty one, and one over 127 bytes, but nothing can read the password " +
					"back, so the provider cannot confirm that DSM stored it whole. Required to create the account, together with `password_wo_version`.",
				Optional:  true,
				WriteOnly: true,
				Sensitive: true,
			},
			"password_wo_version": schema.Int64Attribute{
				Description: "Version of `password_wo`. Change it to send the password again. Setting it on an imported account sends the password.",
				Optional:    true,
			},
			"description": schema.StringAttribute{
				Description:   "The description DSM shows for the account.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"uid": schema.Int64Attribute{
				Description: "The user's ID. The rsync account list does not identify accounts, so the provider binds the account to " +
					"the user: it refuses to change or delete the account of a user whose ID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *fileServiceRsyncAccountResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"user": identityschema.StringAttribute{Description: "The user's name.", RequiredForImport: true},
		},
	}
}

func (r *fileServiceRsyncAccountResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *fileServiceRsyncAccountResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileServiceRsyncAccountResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	kit.CheckSecretVersion("password_wo", config.PasswordWO, config.PasswordWOVersion, &resp.Diagnostics)
}

func (r *fileServiceRsyncAccountResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan, config fileServiceRsyncAccountResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.State.Raw.IsNull() {
		if config.PasswordWO.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "A password is required to create an rsync account",
				"Set password_wo, for example from an ephemeral resource or a variable marked ephemeral.")
		}

		return
	}

	var state fileServiceRsyncAccountResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.User.IsUnknown() && plan.User.ValueString() != state.User.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("user"), "Changing the user of an rsync account is not supported",
			fmt.Sprintf("The account belongs to %q. Declare a new resource for %q, and remove this one.", state.User.ValueString(), plan.User.ValueString()))

		return
	}

	if kit.SecretRotates(plan.PasswordWOVersion, state.PasswordWOVersion) && config.PasswordWO.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "password_wo_version changed, but password_wo is not set",
			"Set password_wo to the new password, or restore password_wo_version.")
	}
}

// rsyncAccountOwner is a DSM user and its rsync account, as one lookup found
// them. A user or account that was not found is zero.
type rsyncAccountOwner struct {
	user         dsmuser.User
	userFound    bool
	account      dsmfileservice.RsyncAccount
	accountFound bool
}

// lookup reads the user and its account.
func (r *fileServiceRsyncAccountResource) lookup(ctx context.Context, name string) (rsyncAccountOwner, error) {
	var (
		o   rsyncAccountOwner
		err error
	)

	if o.user, o.userFound, err = dsmuser.Find(ctx, r.data.Client, name); err != nil {
		return rsyncAccountOwner{}, err
	}

	o.account, o.accountFound, err = dsmfileservice.FindRsyncAccount(ctx, r.data.Client, name)

	return o, err
}

// replaced explains, when the user is not the one in state, that someone
// deleted it and created another.
func (o rsyncAccountOwner) replaced(state fileServiceRsyncAccountResourceModel) (string, bool) {
	if !kit.Known(state.UID) || !o.userFound || *o.user.UID == state.UID.ValueInt64() {
		return "", false
	}

	return kit.ReplacedDetail("user", state.User.ValueString(), "uid", strconv.FormatInt(*o.user.UID, 10), strconv.FormatInt(state.UID.ValueInt64(), 10)), true
}

func setAccountState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, u dsmuser.User, a dsmfileservice.RsyncAccount, version types.Int64, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, fileServiceRsyncAccountResourceModel{
		ID:                types.StringValue(a.Name),
		User:              types.StringValue(a.Name),
		PasswordWO:        types.StringNull(),
		PasswordWOVersion: version,
		Description:       types.StringPointerValue(a.Description),
		UID:               types.Int64PointerValue(u.UID),
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, fileServiceRsyncAccountIdentityModel{User: types.StringValue(a.Name)})...)
	}
}

func (r *fileServiceRsyncAccountResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config fileServiceRsyncAccountResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !kit.Known(config.PasswordWO) {
		resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "A password is required to create an rsync account", "Set password_wo.")
		return
	}

	c := r.data.Client
	name := plan.User.ValueString()

	defer lockAccounts(c)()

	owner, err := r.lookup(ctx, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM rsync accounts before create", err)
		return
	}

	if owner.accountFound {
		resp.Diagnostics.AddAttributeError(path.Root("user"), "rsync account already exists",
			fmt.Sprintf("DSM already has an rsync account for %q. The provider never adopts an existing account; import it with an import block instead.", name))
		return
	}

	if !owner.userFound {
		resp.Diagnostics.AddAttributeError(path.Root("user"), "No such user", fmt.Sprintf("DSM has no local user named %q.", name))
		return
	}

	if err := dsmfileservice.CreateRsyncAccount(ctx, c, name, client.NewSecret(config.PasswordWO.ValueString())); err != nil {
		r.createFailed(ctx, name, owner.user, err, resp)
		return
	}

	var created dsmfileservice.RsyncAccount

	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		a, found, err := dsmfileservice.FindRsyncAccount(ctx, c, name)
		created = a

		return found, err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, rsyncAccountKind, name, err)
		return
	}

	if !converged {
		resp.Diagnostics.AddError("DSM accepted the create, but the rsync account did not appear",
			fmt.Sprintf("No rsync account for %q appeared within the time allowed.", name))
		return
	}

	setAccountState(ctx, &resp.State, resp.Identity, owner.user, created, plan.PasswordWOVersion, &resp.Diagnostics)
}

// createFailed reports a create DSM did not acknowledge. It is never sent
// again: when its outcome is unknown, DSM is read once, and an account found
// then is saved with the error, which taints it.
func (r *fileServiceRsyncAccountResource) createFailed(ctx context.Context, name string, user dsmuser.User, err error, resp *resource.CreateResponse) {
	// A refusal created nothing of ours; an account that appeared meanwhile
	// belongs to someone else.
	if client.ErrorCode(err) == dsmfileservice.CodeRsyncAccountExists {
		resp.Diagnostics.AddAttributeError(path.Root("user"), "rsync account already exists",
			fmt.Sprintf("An rsync account for %q appeared in DSM while this one was being created. The provider never adopts an existing account; import it with an import block instead.", name))
		return
	}

	if client.OutcomeUnknown(err) {
		if a, found, readErr := dsmfileservice.FindRsyncAccount(ctx, r.data.Client, name); readErr == nil && found {
			// The write that carried the password returned an error, so no
			// version reaches state: if the account is untainted, the next
			// apply sends the password again.
			setAccountState(ctx, &resp.State, resp.Identity, user, a, types.Int64Null(), &resp.Diagnostics)
			kit.LostReply(&resp.Diagnostics, rsyncAccountKind, name, false)
		}
	}

	kit.AddError(&resp.Diagnostics, "Creating DSM rsync account", err)
}

func (r *fileServiceRsyncAccountResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fileServiceRsyncAccountResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	owner, err := r.lookup(ctx, state.User.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM rsync account", err)
		return
	}

	if !owner.accountFound {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, fileServiceRsyncAccountIdentityModel{User: state.User})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if detail, replaced := owner.replaced(state); replaced {
		resp.Diagnostics.AddError("User was replaced outside Terraform", detail)
		return
	}

	setAccountState(ctx, &resp.State, resp.Identity, owner.user, owner.account, state.PasswordWOVersion, &resp.Diagnostics)
}

func (r *fileServiceRsyncAccountResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config fileServiceRsyncAccountResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// An error keeps the prior state: a password never sent must not reach
	// state as sent.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name := state.User.ValueString()
	rotate := kit.SecretRotates(plan.PasswordWOVersion, state.PasswordWOVersion)

	if rotate && !kit.Known(config.PasswordWO) {
		resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "password_wo_version changed, but password_wo is not set",
			"Set password_wo to the new password, or restore password_wo_version.")
		return
	}

	defer lockAccounts(c)()

	owner, err := r.lookup(ctx, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM rsync account before update", err)
		return
	}

	if !owner.accountFound {
		resp.Diagnostics.AddError("rsync account was deleted outside Terraform",
			fmt.Sprintf("DSM has no rsync account for %q any more. Refresh, and Terraform plans to create it again.", name))
		return
	}

	if detail, replaced := owner.replaced(state); replaced {
		resp.Diagnostics.AddError("User was replaced outside Terraform", detail)
		return
	}

	if !rotate {
		setAccountState(ctx, &resp.State, resp.Identity, owner.user, owner.account, plan.PasswordWOVersion, &resp.Diagnostics)
		return
	}

	writeErr := dsmfileservice.SetRsyncAccountPassword(ctx, c, name, client.NewSecret(config.PasswordWO.ValueString()))

	// The password cannot be read back: the version reaches state only after
	// DSM acknowledged the write that carried it.
	version := plan.PasswordWOVersion
	if writeErr != nil {
		version = state.PasswordWOVersion

		kit.AddError(&resp.Diagnostics, "Updating DSM rsync account", writeErr)
		resp.Diagnostics.AddError("The password may not have changed",
			"DSM did not acknowledge the write that carried the new password. The prior password_wo_version is kept, so the next apply sends it again.")
	}

	current := owner.account
	if a, found, err := dsmfileservice.FindRsyncAccount(ctx, c, name); err == nil && found {
		current = a
	}

	setAccountState(ctx, &resp.State, resp.Identity, owner.user, current, version, &resp.Diagnostics)
}

func (r *fileServiceRsyncAccountResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fileServiceRsyncAccountResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.User.ValueString()

	defer lockAccounts(c)()

	owner, err := r.lookup(ctx, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM rsync account before delete", err)
		return
	}

	if !owner.accountFound {
		return
	}

	if detail, replaced := owner.replaced(state); replaced {
		resp.Diagnostics.AddError("User was replaced outside Terraform", detail)
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM rsync account",
		Err:     dsmfileservice.DeleteRsyncAccount(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmfileservice.FindRsyncAccount(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmfileservice.CodeRsyncNoUser },
		NotStored:   fmt.Sprintf("The rsync account for %q is still listed.", name),
	})
}

func (r *fileServiceRsyncAccountResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("user"), path.Root("user"), req, resp)
}

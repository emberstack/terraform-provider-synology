package iscsi

import (
	"context"
	"fmt"
	"slices"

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
	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const targetKind = "iSCSI target"

// maxCHAPUser is the longest CHAP user name DSM keeps, in bytes: it cuts a
// longer one.
const maxCHAPUser = 63

var (
	_ resource.ResourceWithConfigure      = (*iscsiTargetResource)(nil)
	_ resource.ResourceWithImportState    = (*iscsiTargetResource)(nil)
	_ resource.ResourceWithIdentity       = (*iscsiTargetResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*iscsiTargetResource)(nil)
	_ resource.ResourceWithValidateConfig = (*iscsiTargetResource)(nil)
)

// NewISCSITargetResource returns the synology_iscsi_target resource.
func NewISCSITargetResource() resource.Resource {
	return &iscsiTargetResource{}
}

type iscsiTargetResource struct {
	data *kit.ProviderData
}

type iscsiTargetResourceModel struct {
	ID                          types.String `tfsdk:"id"`
	Name                        types.String `tfsdk:"name"`
	IQN                         types.String `tfsdk:"iqn"`
	CHAPUser                    types.String `tfsdk:"chap_user"`
	CHAPPasswordWO              types.String `tfsdk:"chap_password_wo"`
	CHAPPasswordWOVersion       types.Int64  `tfsdk:"chap_password_wo_version"`
	MutualCHAPUser              types.String `tfsdk:"mutual_chap_user"`
	MutualCHAPPasswordWO        types.String `tfsdk:"mutual_chap_password_wo"`
	MutualCHAPPasswordWOVersion types.Int64  `tfsdk:"mutual_chap_password_wo_version"`
	LUNUUIDs                    types.Set    `tfsdk:"lun_uuids"`
	TargetID                    types.Int64  `tfsdk:"target_id"`
}

func (r *iscsiTargetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iscsi_target"
}

func (r *iscsiTargetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An iSCSI target (SAN Manager > iSCSI), with its CHAP authentication and the LUNs it presents. Creating refuses " +
			"a target name that exists (import it instead); renaming is refused. CHAP passwords are write-only and never stored: " +
			"one is sent on create, when its user is turned on, and whenever its version changes. DSM reuses a deleted target's " +
			"id for the next one, so a target replaced outside Terraform under the same name may go unnoticed.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The target name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Target name, unique on DSM. Changing it is refused; rename it in SAN Manager and import it.",
				Required:    true,
			},
			"iqn": schema.StringAttribute{
				Description: "The target's iSCSI Qualified Name, such as `iqn.2000-01.com.example:storage.lun1`. " +
					"DSM refuses one another target has when it creates a target, but not when it changes one: keep it unique. " +
					"Required: DSM's own default embeds the host name.",
				Required: true,
			},
			"chap_user": schema.StringAttribute{
				Description: "CHAP user name, up to 63 bytes; initiators must authenticate with it. Unset, the target takes no " +
					"authentication. Turning CHAP on needs `chap_password_wo`.",
				Optional: true,
			},
			"chap_password_wo": schema.StringAttribute{
				Description: "CHAP password, write-only. SAN Manager and many initiators want 12 to 16 characters. DSM accepts a shorter or " +
					"longer one, but the provider never reads it back, so it cannot confirm that DSM stored it whole. Sent on create, when " +
					"CHAP is turned on (also after it was turned off in DSM) and when `chap_password_wo_version` changes.",
				Optional:  true,
				WriteOnly: true,
				Sensitive: true,
			},
			"chap_password_wo_version": schema.Int64Attribute{
				Description: "Version of `chap_password_wo`. Change it to send the password again.",
				Optional:    true,
			},
			"mutual_chap_user": schema.StringAttribute{
				Description: "Mutual CHAP user name, up to 63 bytes: the target authenticates to initiators with it. Needs `chap_user`, " +
					"and turning it on needs `mutual_chap_password_wo`.",
				Optional: true,
			},
			"mutual_chap_password_wo": schema.StringAttribute{
				Description: "Mutual CHAP password, write-only; many initiators want it to differ from `chap_password_wo`. As with that " +
					"password, the provider cannot confirm that DSM stored it whole. Sent on create, when mutual CHAP is turned on (also " +
					"after it was turned off in DSM) and when `mutual_chap_password_wo_version` changes.",
				Optional:  true,
				WriteOnly: true,
				Sensitive: true,
			},
			"mutual_chap_password_wo_version": schema.Int64Attribute{
				Description: "Version of `mutual_chap_password_wo`. Change it to send the password again.",
				Optional:    true,
			},
			"lun_uuids": schema.SetAttribute{
				Description: "UUIDs of the LUNs the target presents, such as `synology_iscsi_lun.data.uuid`. Unset, the mapping is " +
					"not managed: it shows what DSM has, and a plan that updates the target shows it as unknown and the apply never " +
					"writes it. An empty set presents none. Set, it is authoritative: an apply that finds the mapping changed in DSM " +
					"since the plan stops.",
				Optional:      true,
				Computed:      true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.Set{kit.KeepUnset()},
			},
			"target_id": schema.Int64Attribute{
				Description:   "DSM's id for the target.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *iscsiTargetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{Description: "Target name.", RequiredForImport: true},
		},
	}
}

func (r *iscsiTargetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *iscsiTargetResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config iscsiTargetResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.IQN; kit.Known(v) && v.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(path.Root("iqn"), "Invalid IQN",
			"Set iqn to an iSCSI name, such as iqn.2000-01.com.example:storage.")
	}

	for _, u := range []struct {
		at string
		v  types.String
	}{{"chap_user", config.CHAPUser}, {"mutual_chap_user", config.MutualCHAPUser}} {
		if kit.Known(u.v) && (u.v.ValueString() == "" || len(u.v.ValueString()) > maxCHAPUser) {
			resp.Diagnostics.AddAttributeError(path.Root(u.at), "Invalid CHAP user name",
				fmt.Sprintf("A CHAP user name has 1 to %d bytes.", maxCHAPUser))
		}
	}

	if !config.MutualCHAPUser.IsNull() && config.CHAPUser.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("mutual_chap_user"), "Mutual CHAP needs CHAP",
			"Set chap_user too: mutual CHAP adds the target's own credentials to the initiator's.")
	}

	for _, s := range []struct {
		user, password string
		u, p           types.String
		v              types.Int64
	}{
		{"chap_user", "chap_password_wo", config.CHAPUser, config.CHAPPasswordWO, config.CHAPPasswordWOVersion},
		{"mutual_chap_user", "mutual_chap_password_wo", config.MutualCHAPUser, config.MutualCHAPPasswordWO, config.MutualCHAPPasswordWOVersion},
	} {
		kit.CheckSecretVersion(s.password, s.p, s.v, &resp.Diagnostics)

		if kit.Known(s.p) && s.u.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root(s.password), s.password+" without "+s.user,
				"A CHAP password belongs to a CHAP user name: set "+s.user+" too.")
		}

		// DSM refuses to create a target with a CHAP user and no password
		// (18990708).
		if kit.Known(s.p) && s.p.ValueString() == "" {
			resp.Diagnostics.AddAttributeError(path.Root(s.password), "Invalid CHAP password", s.password+" must not be empty.")
		}
	}
}

// turnedOn reports a CHAP user the plan has and the state has not.
func turnedOn(plan, state types.String) bool {
	return !plan.IsNull() && state.IsNull()
}

// requirePasswords refuses to turn on a CHAP user whose password the
// configuration does not set: DSM may hold none. state is the zero model
// before a create. ModifyPlan runs it with every value known, also at apply;
// Create and Update repeat it so that no write relies on that.
func requirePasswords(plan, config, state iscsiTargetResourceModel, diags *diag.Diagnostics) bool {
	complete := true

	for _, u := range []struct {
		password    string
		plan, state types.String
		secret      types.String
	}{
		{"chap_password_wo", plan.CHAPUser, state.CHAPUser, config.CHAPPasswordWO},
		{"mutual_chap_password_wo", plan.MutualCHAPUser, state.MutualCHAPUser, config.MutualCHAPPasswordWO},
	} {
		if turnedOn(u.plan, u.state) && !u.secret.IsUnknown() && u.secret.ValueString() == "" {
			diags.AddAttributeError(path.Root(u.password), "A CHAP password is needed",
				fmt.Sprintf("Turning this CHAP user on needs %s with its %s_version, so DSM gets a password with it.", u.password, u.password))

			complete = false
		}
	}

	return complete
}

func (r *iscsiTargetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan, config, state iscsiTargetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	creating := req.State.Raw.IsNull()
	if !creating {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}

	if resp.Diagnostics.HasError() {
		return
	}

	// lun_uuids unset is not managed: when an update is due, the mapping is
	// planned as unknown, so the apply neither writes it from a plan DSM may
	// have moved on from nor fails on a LUN deleted since, and its read-back
	// shows what DSM presents then. A plan with nothing to do stays empty.
	if !creating && config.LUNUUIDs.IsNull() && !req.Plan.Raw.Equal(req.State.Raw) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("lun_uuids"), types.SetUnknown(types.StringType))...)
	}

	if !creating && !plan.Name.IsUnknown() && plan.Name.ValueString() != state.Name.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Renaming an iSCSI target is not supported",
			fmt.Sprintf("Changing name from %q to %q would delete the target, cutting off its initiators, and create another. "+
				"Rename it in SAN Manager and import it under the new name, or declare a new resource.", state.Name.ValueString(), plan.Name.ValueString()))
	}

	requirePasswords(plan, config, state, &resp.Diagnostics)

	for _, s := range []struct {
		password, version string
		secret            types.String
		plan, state       types.Int64
	}{
		{"chap_password_wo", "chap_password_wo_version", config.CHAPPasswordWO, plan.CHAPPasswordWOVersion, state.CHAPPasswordWOVersion},
		{"mutual_chap_password_wo", "mutual_chap_password_wo_version", config.MutualCHAPPasswordWO, plan.MutualCHAPPasswordWOVersion, state.MutualCHAPPasswordWOVersion},
	} {
		if s.secret.IsNull() && kit.SecretRotates(s.plan, s.state) {
			resp.Diagnostics.AddAttributeError(path.Root(s.password), s.version+" changed, but "+s.password+" is not set",
				"Set "+s.password+" to the new password, or restore "+s.version+".")
		}
	}
}

// chapFrom builds the authentication a write sends: the configured users, and
// the password of each one that is turned on or whose version changes. state
// is the zero model before a create.
func chapFrom(plan, config, state iscsiTargetResourceModel) dsmiscsi.CHAP {
	auth := dsmiscsi.CHAP{AuthType: dsmiscsi.AuthNone}

	if plan.CHAPUser.IsNull() {
		return auth
	}

	auth.AuthType, auth.User = dsmiscsi.AuthCHAP, plan.CHAPUser.ValueString()
	if turnedOn(plan.CHAPUser, state.CHAPUser) || kit.SecretRotates(plan.CHAPPasswordWOVersion, state.CHAPPasswordWOVersion) {
		auth.Password = client.NewSecret(config.CHAPPasswordWO.ValueString())
	}

	if plan.MutualCHAPUser.IsNull() {
		return auth
	}

	auth.AuthType, auth.MutualUser = dsmiscsi.AuthMutualCHAP, plan.MutualCHAPUser.ValueString()
	if turnedOn(plan.MutualCHAPUser, state.MutualCHAPUser) || kit.SecretRotates(plan.MutualCHAPPasswordWOVersion, state.MutualCHAPPasswordWOVersion) {
		auth.MutualPassword = client.NewSecret(config.MutualCHAPPasswordWO.ValueString())
	}

	return auth
}

// targetMatches reports whether DSM's target has the configured IQN and
// users.
func targetMatches(t dsmiscsi.Target, iqn string, auth dsmiscsi.CHAP) bool {
	if dsm.Deref(t.IQN) != iqn || t.AuthType == nil || *t.AuthType != auth.AuthType {
		return false
	}

	return (auth.AuthType == dsmiscsi.AuthNone || dsm.Deref(t.CHAPUser()) == auth.User) &&
		(auth.AuthType != dsmiscsi.AuthMutualCHAP || dsm.Deref(t.MutualCHAPUser()) == auth.MutualUser)
}

// managedLUNs returns the LUNs lun_uuids holds, sorted, and whether it manages
// the mapping: unset or unknown, it does not.
func managedLUNs(ctx context.Context, lunUUIDs types.Set, diags *diag.Diagnostics) (luns []string, managed bool) {
	if !kit.Known(lunUUIDs) {
		return nil, false
	}

	diags.Append(lunUUIDs.ElementsAs(ctx, &luns, false)...)
	slices.Sort(luns)

	return luns, true
}

// listedLUNs returns the uuids of the LUNs DSM lists and is not deleting.
// Listing also registers every LUN with the write guard, the ones an unmap
// removes included, so it runs whenever the mapping is managed, also for an
// empty set.
func (r *iscsiTargetResource) listedLUNs(ctx context.Context, diags *diag.Diagnostics) ([]string, bool) {
	all, err := dsmiscsi.ListLUNs(ctx, r.data.Client)
	if err != nil {
		kit.AddError(diags, "Reading DSM iSCSI LUNs", err)
		return nil, false
	}

	listed := make([]string, 0, len(all))

	for _, l := range all {
		if !l.Deleting() {
			listed = append(listed, l.UUID)
		}
	}

	return listed, true
}

// checkLUNs refuses LUN uuids that are not among the listed ones.
func checkLUNs(luns, listed []string, diags *diag.Diagnostics) bool {
	for _, uuid := range luns {
		if !slices.Contains(listed, uuid) {
			diags.AddAttributeError(path.Root("lun_uuids"), "No such iSCSI LUN",
				fmt.Sprintf("DSM lists no iSCSI LUN with UUID %q.", uuid))
		}
	}

	return !diags.HasError()
}

// sameLUNs reports whether two sorted mappings agree on the listed LUNs. A LUN
// deleted since one of them was read does not count: when one apply removes or
// replaces a LUN and updates its target, Terraform deletes the LUN first, and
// the mapping goes with it.
func sameLUNs(a, b, listed []string) bool {
	present := func(luns []string) []string {
		return slices.DeleteFunc(slices.Clone(luns), func(uuid string) bool { return !slices.Contains(listed, uuid) })
	}

	return slices.Equal(present(a), present(b))
}

// reconcileMapping unmaps and maps LUNs until the target presents exactly
// want. It returns the first write error.
func reconcileMapping(ctx context.Context, c *client.Client, t dsmiscsi.Target, want []string) error {
	var add, remove []string

	for _, uuid := range want {
		if !slices.Contains(t.LUNs, uuid) {
			add = append(add, uuid)
		}
	}

	for _, uuid := range t.LUNs {
		if !slices.Contains(want, uuid) {
			remove = append(remove, uuid)
		}
	}

	if len(remove) > 0 {
		if err := dsmiscsi.UnmapLUNs(ctx, c, t.ID, remove); err != nil {
			return err
		}
	}

	if len(add) > 0 {
		return dsmiscsi.MapLUNs(ctx, c, t.ID, add)
	}

	return nil
}

func (r *iscsiTargetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config iscsiTargetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !requirePasswords(plan, config, iscsiTargetResourceModel{}, &resp.Diagnostics) {
		return
	}

	c := r.data.Client
	name, iqn := plan.Name.ValueString(), plan.IQN.ValueString()
	auth := chapFrom(plan, config, iscsiTargetResourceModel{})

	luns, managed := managedLUNs(ctx, plan.LUNUUIDs, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	_, exists, err := dsmiscsi.FindTarget(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI targets before create", err)
		return
	}

	if exists {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "iSCSI target already exists",
			fmt.Sprintf("DSM already has an iSCSI target named %q. The provider never adopts an existing target; import it with an import block instead.", name))

		return
	}

	if managed {
		listed, ok := r.listedLUNs(ctx, &resp.Diagnostics)
		if !ok || !checkLUNs(luns, listed, &resp.Diagnostics) {
			return
		}
	}

	id, err := dsmiscsi.CreateTarget(ctx, c, name, iqn, auth)
	if err != nil {
		switch {
		case client.ErrorCode(err) == dsmiscsi.CodeTargetNameTaken:
			resp.Diagnostics.AddAttributeError(path.Root("name"), "iSCSI target already exists",
				fmt.Sprintf("An iSCSI target named %q appeared in DSM while this one was being created. The provider never adopts an existing target; import it instead.", name))
		case !client.OutcomeUnknown(err):
			kit.AddError(&resp.Diagnostics, "Creating DSM iSCSI target", err)
		default:
			if t, found, readErr := dsmiscsi.FindTarget(ctx, c, name); readErr == nil && found {
				setTargetState(ctx, &resp.State, resp.Identity, t, plan.passwordVersions(), &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, targetKind, name, false)
			}

			kit.AddError(&resp.Diagnostics, "Creating DSM iSCSI target", err)
		}

		return
	}

	var created dsmiscsi.Target

	found, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		t, found, err := dsmiscsi.FindTarget(ctx, c, name)
		created = t

		return found, err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, targetKind, name, err)
		return
	}

	if !found || created.ID != id {
		resp.Diagnostics.AddError("DSM accepted the create, but the iSCSI target did not appear",
			fmt.Sprintf("No iSCSI target named exactly %q with id %d appeared. Check SAN Manager.", name, id))

		return
	}

	switch {
	case !targetMatches(created, iqn, auth):
		kit.NotStored(&resp.Diagnostics, targetKind, "IQN or CHAP users", false)
	case managed && !slices.Equal(created.LUNs, luns):
		created = r.writeMapping(ctx, created, luns, &resp.Diagnostics)
	}

	// The passwords went out with the create, so state takes their versions.
	setTargetState(ctx, &resp.State, resp.Identity, created, plan.passwordVersions(), &resp.Diagnostics)
}

// writeMapping makes the target t present exactly luns, reports the outcome in
// diags, and returns the target as DSM last showed it.
func (r *iscsiTargetResource) writeMapping(ctx context.Context, t dsmiscsi.Target, luns []string, diags *diag.Diagnostics) dsmiscsi.Target {
	c := r.data.Client
	latest := t

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Mapping LUNs to the DSM iSCSI target",
		Err:     reconcileMapping(ctx, c, t, luns),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			got, found, err := dsmiscsi.FindTarget(ctx, c, t.Name)
			if found {
				latest = got
			}

			return found && got.ID == t.ID && slices.Equal(got.LUNs, luns), err
		},
		NotStored: "The target's LUNs read back differently from lun_uuids.",
	})

	return latest
}

// writeSettings writes the IQN and authentication of the target t and reports
// the outcome in diags. It returns the target as DSM last showed it, whether
// DSM took the write, and with it the passwords, and whether it shows it.
func (r *iscsiTargetResource) writeSettings(ctx context.Context, t dsmiscsi.Target, iqn string, auth dsmiscsi.CHAP,
	diags *diag.Diagnostics,
) (latest dsmiscsi.Target, taken, shown bool) {
	const summary = "Updating DSM iSCSI target"

	c := r.data.Client
	latest = t
	writeErr := dsmiscsi.SetTarget(ctx, c, t.ID, iqn, auth)

	// No read shows a password, so none can prove that a failed write that
	// carried one took effect: DSM is read once, for state only.
	if writeErr != nil && auth.HasPassword() {
		kit.AddError(diags, summary, writeErr)
		diags.AddError("The CHAP password may not have changed",
			"DSM did not acknowledge the write that carried the new password. The prior version is kept, so the next apply sends it again.")

		got, found, err := dsmiscsi.FindTarget(ctx, c, t.Name)
		if err != nil {
			kit.AddError(diags, "Reading DSM after the change", err)
		} else if found {
			latest = got
		}

		return latest, false, false
	}

	shown = kit.Settle(ctx, diags, kit.Write{
		Summary: summary,
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			got, found, err := dsmiscsi.FindTarget(ctx, c, t.Name)
			if found {
				latest = got
			}

			return found && targetMatches(got, iqn, auth), err
		},
		NotStored: "The target's IQN or CHAP users read back differently from the configuration.",
	})

	return latest, writeErr == nil || shown, shown
}

func (r *iscsiTargetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state iscsiTargetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	t, found, err := dsmiscsi.FindTarget(ctx, r.data.Client, state.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI target", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, nameIdentityModel{Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if targetReplaced(state, t) {
		resp.Diagnostics.AddError("iSCSI target was replaced outside Terraform", targetReplacedDetail(state, t))
		return
	}

	setTargetState(ctx, &resp.State, resp.Identity, t, state.passwordVersions(), &resp.Diagnostics)
}

func (r *iscsiTargetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config, state iscsiTargetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	if !requirePasswords(plan, config, state, &resp.Diagnostics) {
		return
	}

	c := r.data.Client
	name, iqn := state.Name.ValueString(), plan.IQN.ValueString()
	auth := chapFrom(plan, config, state)

	luns, managed := managedLUNs(ctx, plan.LUNUUIDs, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	current, found, err := dsmiscsi.FindTarget(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI target before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("iSCSI target is missing on DSM", fmt.Sprintf("DSM no longer lists iSCSI target %q. Refresh to see what Terraform plans next.", name))
		return
	}

	if targetReplaced(state, current) {
		resp.Diagnostics.AddError("iSCSI target was replaced outside Terraform", targetReplacedDetail(state, current))
		return
	}

	if managed {
		listed, ok := r.listedLUNs(ctx, &resp.Diagnostics)
		if !ok {
			return
		}

		// A managed mapping is authoritative: a change made in DSM after the
		// plan would be undone unseen, so the apply stops instead.
		before, tracked := managedLUNs(ctx, state.LUNUUIDs, &resp.Diagnostics)
		if tracked && !sameLUNs(current.LUNs, before, listed) {
			resp.Diagnostics.AddError("iSCSI target mapping changed after the plan",
				fmt.Sprintf("The LUNs target %q presents in DSM differ from the ones the plan was made against, so the apply stops instead of "+
					"undoing changes nobody reviewed. Run terraform plan again.", name))

			return
		}

		if !checkLUNs(luns, listed, &resp.Diagnostics) {
			return
		}
	}

	// taken is whether the password versions go to state: only once DSM took
	// the write that carried the passwords, or when there was nothing to send.
	taken, shown := true, true
	if auth.HasPassword() || !targetMatches(current, iqn, auth) {
		current, taken, shown = r.writeSettings(ctx, current, iqn, auth, &resp.Diagnostics)
	}

	if shown && managed && !slices.Equal(current.LUNs, luns) {
		current = r.writeMapping(ctx, current, luns, &resp.Diagnostics)
	}

	versions := state.passwordVersions()
	if taken {
		versions = plan.passwordVersions()
	}

	setTargetState(ctx, &resp.State, resp.Identity, current, versions, &resp.Diagnostics)
}

func (r *iscsiTargetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state iscsiTargetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	current, found, err := dsmiscsi.FindTarget(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI target before delete", err)
		return
	}

	if !found {
		return
	}

	if targetReplaced(state, current) {
		resp.Diagnostics.AddError("iSCSI target was replaced outside Terraform", targetReplacedDetail(state, current))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM iSCSI target",
		Err:     dsmiscsi.DeleteTarget(ctx, c, current.ID),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmiscsi.FindTarget(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmiscsi.CodeTargetNotFound },
		NotStored:   fmt.Sprintf("iSCSI target %q is still listed.", name),
	})
}

func (r *iscsiTargetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}

func targetReplaced(state iscsiTargetResourceModel, t dsmiscsi.Target) bool {
	return kit.Known(state.TargetID) && t.ID != state.TargetID.ValueInt64()
}

func targetReplacedDetail(state iscsiTargetResourceModel, t dsmiscsi.Target) string {
	return kit.ReplacedDetail(targetKind, state.Name.ValueString(), "id", fmt.Sprint(t.ID), fmt.Sprint(state.TargetID.ValueInt64()))
}

// passwordVersions are the versions of the passwords DSM holds, which only
// Terraform knows.
type passwordVersions struct {
	CHAP, Mutual types.Int64
}

func (m iscsiTargetResourceModel) passwordVersions() passwordVersions {
	return passwordVersions{CHAP: m.CHAPPasswordWOVersion, Mutual: m.MutualCHAPPasswordWOVersion}
}

// setTargetState writes the observed target to state and identity, with the
// versions of the passwords DSM took.
func setTargetState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, t dsmiscsi.Target,
	versions passwordVersions, diags *diag.Diagnostics,
) {
	luns, ds := types.SetValueFrom(ctx, types.StringType, t.LUNs)
	diags.Append(ds...)

	model := iscsiTargetResourceModel{
		ID:                          types.StringValue(t.Name),
		Name:                        types.StringValue(t.Name),
		IQN:                         types.StringPointerValue(t.IQN),
		CHAPUser:                    types.StringPointerValue(t.CHAPUser()),
		CHAPPasswordWO:              types.StringNull(),
		CHAPPasswordWOVersion:       versions.CHAP,
		MutualCHAPUser:              types.StringPointerValue(t.MutualCHAPUser()),
		MutualCHAPPasswordWO:        types.StringNull(),
		MutualCHAPPasswordWOVersion: versions.Mutual,
		LUNUUIDs:                    luns,
		TargetID:                    types.Int64Value(t.ID),
	}

	if model.CHAPPasswordWOVersion.IsUnknown() {
		model.CHAPPasswordWOVersion = types.Int64Null()
	}

	if model.MutualCHAPPasswordWOVersion.IsUnknown() {
		model.MutualCHAPPasswordWOVersion = types.Int64Null()
	}

	diags.Append(state.Set(ctx, model)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, nameIdentityModel{Name: types.StringValue(t.Name)})...)
	}
}

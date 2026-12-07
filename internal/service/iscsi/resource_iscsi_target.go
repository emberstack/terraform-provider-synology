package iscsi

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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
	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const targetKind = "iSCSI target"

// Limits DSM's iSCSI Manager puts on a target's fields.
const (
	maxIQN      = 128
	maxCHAPUser = 64
	minSecret   = 12
	maxSecret   = 16
)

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
			"a target name that exists (import it instead); renaming is refused. CHAP passwords are write-only: they are sent on " +
			"create and whenever their version changes, and never stored. A target an initiator is connected to is not deleted. " +
			"DSM reuses a deleted target's id for the next one, so a target replaced outside Terraform under the same name may go " +
			"unnoticed.",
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
				Description: "The target's iSCSI Qualified Name, unique on DSM, up to 128 characters, such as " +
					"`iqn.2000-01.com.example:storage.lun1`. Required: DSM's own default embeds the host name.",
				Required: true,
			},
			"chap_user": schema.StringAttribute{
				Description: "CHAP user name, up to 64 characters; initiators must authenticate with it. Unset, the target takes no " +
					"authentication. Turning CHAP on needs `chap_password_wo` with a new `chap_password_wo_version`.",
				Optional: true,
			},
			"chap_password_wo": schema.StringAttribute{
				Description: "CHAP password, write-only, 12 to 16 characters. Sent on create and when `chap_password_wo_version` changes.",
				Optional:    true,
				WriteOnly:   true,
				Sensitive:   true,
			},
			"chap_password_wo_version": schema.Int64Attribute{
				Description: "Version of `chap_password_wo`. Change it to send the password again.",
				Optional:    true,
			},
			"mutual_chap_user": schema.StringAttribute{
				Description: "Mutual CHAP user name, up to 64 characters: the target authenticates to initiators with it. Needs `chap_user`.",
				Optional:    true,
			},
			"mutual_chap_password_wo": schema.StringAttribute{
				Description: "Mutual CHAP password, write-only, 12 to 16 characters, different from `chap_password_wo`. Sent on " +
					"create and when `mutual_chap_password_wo_version` changes.",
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

func known(v types.String) bool { return !v.IsNull() && !v.IsUnknown() }

func (r *iscsiTargetResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config iscsiTargetResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.IQN; known(v) {
		s := v.ValueString()
		if s == "" || utf8.RuneCountInString(s) > maxIQN || strings.IndexFunc(s, unicode.IsSpace) >= 0 {
			resp.Diagnostics.AddAttributeError(path.Root("iqn"), "Invalid IQN",
				fmt.Sprintf("Set iqn to an iSCSI name of at most %d characters without spaces, such as iqn.2000-01.com.example:storage.", maxIQN))
		}
	}

	for _, u := range []struct {
		at string
		v  types.String
	}{{"chap_user", config.CHAPUser}, {"mutual_chap_user", config.MutualCHAPUser}} {
		if known(u.v) && (u.v.ValueString() == "" || utf8.RuneCountInString(u.v.ValueString()) > maxCHAPUser) {
			resp.Diagnostics.AddAttributeError(path.Root(u.at), "Invalid CHAP user name",
				fmt.Sprintf("A CHAP user name has 1 to %d characters.", maxCHAPUser))
		}
	}

	if !config.MutualCHAPUser.IsNull() && config.CHAPUser.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("mutual_chap_user"), "Mutual CHAP needs CHAP",
			"Set chap_user too: mutual CHAP adds the target's own credentials to the initiator's.")
	}

	for _, s := range []struct {
		user, password, version string
		u, p                    types.String
		v                       types.Int64
	}{
		{"chap_user", "chap_password_wo", "chap_password_wo_version", config.CHAPUser, config.CHAPPasswordWO, config.CHAPPasswordWOVersion},
		{"mutual_chap_user", "mutual_chap_password_wo", "mutual_chap_password_wo_version", config.MutualCHAPUser, config.MutualCHAPPasswordWO, config.MutualCHAPPasswordWOVersion},
	} {
		switch {
		case !s.p.IsNull() && s.v.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root(s.version), "Missing "+s.version,
				"Set "+s.version+" together with "+s.password+", and change it whenever the password should be sent again.")
		case s.p.IsNull() && !s.v.IsNull() && !s.v.IsUnknown():
			resp.Diagnostics.AddAttributeError(path.Root(s.version), s.version+" without "+s.password,
				s.version+" only means something together with "+s.password+".")
		case !s.p.IsNull() && s.u.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root(s.password), s.password+" without "+s.user,
				"A CHAP password belongs to a CHAP user name: set "+s.user+" too.")
		}

		if known(s.p) {
			if n := utf8.RuneCountInString(s.p.ValueString()); n < minSecret || n > maxSecret {
				resp.Diagnostics.AddAttributeError(path.Root(s.password), "Invalid CHAP password",
					fmt.Sprintf("A CHAP password has %d to %d characters, as initiators require.", minSecret, maxSecret))
			}
		}
	}

	if known(config.CHAPPasswordWO) && known(config.MutualCHAPPasswordWO) && config.CHAPPasswordWO.ValueString() == config.MutualCHAPPasswordWO.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("mutual_chap_password_wo"), "Mutual CHAP password repeats the CHAP password",
			"The mutual CHAP password must differ from the CHAP password.")
	}
}

// versionChanged reports a known, non-null version that differs from the one
// in state, or any version on create.
func versionChanged(plan, state types.Int64, creating bool) bool {
	if plan.IsNull() || plan.IsUnknown() {
		return false
	}

	return creating || state.IsNull() || state.ValueInt64() != plan.ValueInt64()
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

	// A user turned on needs a password sent with it: DSM may hold none.
	for _, s := range []struct {
		password, version   string
		planUser, stateUser types.String
		p                   types.String
		planV, stateV       types.Int64
	}{
		{"chap_password_wo", "chap_password_wo_version", plan.CHAPUser, state.CHAPUser, config.CHAPPasswordWO, plan.CHAPPasswordWOVersion, state.CHAPPasswordWOVersion},
		{"mutual_chap_password_wo", "mutual_chap_password_wo_version", plan.MutualCHAPUser, state.MutualCHAPUser, config.MutualCHAPPasswordWO, plan.MutualCHAPPasswordWOVersion, state.MutualCHAPPasswordWOVersion},
	} {
		turnedOn := !s.planUser.IsNull() && (creating || s.stateUser.IsNull())
		sends := versionChanged(s.planV, s.stateV, creating)

		switch {
		case s.planV.IsUnknown():
			// Known at apply; ValidateConfig pairs it with the password.
		case turnedOn && !sends:
			resp.Diagnostics.AddAttributeError(path.Root(s.password), "A CHAP password is needed",
				fmt.Sprintf("Turning this CHAP user on needs %s with a new %s, so DSM gets a password with it.", s.password, s.version))
		case sends && s.p.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root(s.password), s.version+" changed, but "+s.password+" is not set",
				"Set "+s.password+" to the new password, or restore "+s.version+".")
		}
	}
}

// chapFrom builds the authentication a write sends: the configured users,
// and the passwords whose version changes.
func chapFrom(plan, config, state iscsiTargetResourceModel, creating bool) dsmiscsi.CHAP {
	var auth dsmiscsi.CHAP

	if !plan.CHAPUser.IsNull() {
		auth.AuthType, auth.User = 1, plan.CHAPUser.ValueString()
		if versionChanged(plan.CHAPPasswordWOVersion, state.CHAPPasswordWOVersion, creating) {
			auth.Password = client.NewSecret(config.CHAPPasswordWO.ValueString())
		}
	}

	if !plan.CHAPUser.IsNull() && !plan.MutualCHAPUser.IsNull() {
		auth.AuthType, auth.MutualUser = 2, plan.MutualCHAPUser.ValueString()
		if versionChanged(plan.MutualCHAPPasswordWOVersion, state.MutualCHAPPasswordWOVersion, creating) {
			auth.MutualPassword = client.NewSecret(config.MutualCHAPPasswordWO.ValueString())
		}
	}

	return auth
}

// targetMatches reports whether DSM's target has the configured IQN and
// users.
func targetMatches(t dsmiscsi.Target, iqn string, auth dsmiscsi.CHAP) bool {
	if deref(t.IQN) != iqn || t.AuthType == nil || *t.AuthType != auth.AuthType {
		return false
	}

	return (auth.AuthType < 1 || deref(t.User) == auth.User) && (auth.AuthType < 2 || deref(t.MutualUser) == auth.MutualUser)
}

// wantedLUNs returns the configured LUN set, or nil when it is not managed.
func wantedLUNs(ctx context.Context, plan iscsiTargetResourceModel, diags *diag.Diagnostics) []string {
	if plan.LUNUUIDs.IsNull() || plan.LUNUUIDs.IsUnknown() {
		return nil
	}

	luns := []string{}
	diags.Append(plan.LUNUUIDs.ElementsAs(ctx, &luns, false)...)
	slices.Sort(luns)

	return luns
}

// checkLUNs refuses LUN uuids DSM does not list. Listing also registers every
// LUN with the write guard, the ones an unmap removes included, so it runs
// whenever the mapping is managed, also for an empty set.
func (r *iscsiTargetResource) checkLUNs(ctx context.Context, luns []string, diags *diag.Diagnostics) bool {
	if luns == nil {
		return true
	}

	all, err := dsmiscsi.ListLUNs(ctx, r.data.Client)
	if err != nil {
		kit.AddError(diags, "Reading DSM iSCSI LUNs", err)
		return false
	}

	for _, uuid := range luns {
		if !slices.ContainsFunc(all, func(l dsmiscsi.LUN) bool { return l.UUID == uuid && !l.Deleting() }) {
			diags.AddAttributeError(path.Root("lun_uuids"), "No such iSCSI LUN",
				fmt.Sprintf("DSM lists no iSCSI LUN with UUID %q.", uuid))
		}
	}

	return !diags.HasError()
}

// mapLUNs maps and unmaps so the target presents want. It reports the first
// write error.
func mapLUNs(ctx context.Context, c *client.Client, t dsmiscsi.Target, want []string) error {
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
		if err := dsmiscsi.UnmapLUNs(ctx, c, t, remove); err != nil {
			return err
		}
	}

	if len(add) > 0 {
		return dsmiscsi.MapLUNs(ctx, c, t, add)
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

	c := r.data.Client
	name, iqn := plan.Name.ValueString(), plan.IQN.ValueString()
	auth := chapFrom(plan, config, iscsiTargetResourceModel{}, true)
	luns := wantedLUNs(ctx, plan, &resp.Diagnostics)

	if (auth.AuthType >= 1 && auth.Password.IsZero()) || (auth.AuthType == 2 && auth.MutualPassword.IsZero()) {
		resp.Diagnostics.AddError("A CHAP password is needed", "Set the CHAP passwords of every CHAP user the target has.")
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

	if !r.checkLUNs(ctx, luns, &resp.Diagnostics) {
		return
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
				r.setState(ctx, &resp.State, resp.Identity, t, plan, &resp.Diagnostics)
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

	// Passwords were sent with the create: their versions go to state.
	r.setState(ctx, &resp.State, resp.Identity, created, plan, &resp.Diagnostics)

	if !targetMatches(created, iqn, auth) {
		kit.NotStored(&resp.Diagnostics, targetKind, "IQN or CHAP users", false)
		return
	}

	if luns == nil || slices.Equal(created.LUNs, luns) {
		return
	}

	r.settleLUNs(ctx, created, luns, plan, &resp.State, resp.Identity, &resp.Diagnostics)
}

// settleLUNs maps the target's LUNs and reads it back into state.
func (r *iscsiTargetResource) settleLUNs(ctx context.Context, t dsmiscsi.Target, luns []string, versions iscsiTargetResourceModel,
	state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics,
) {
	c := r.data.Client
	name := t.Name

	var mapped dsmiscsi.Target
	kit.Settle(ctx, diags, kit.Write{
		Summary: "Mapping LUNs to the DSM iSCSI target",
		Err:     mapLUNs(ctx, c, t, luns),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			got, found, err := dsmiscsi.FindTarget(ctx, c, name)
			if found {
				mapped = got
			}

			return found && got.ID == t.ID && slices.Equal(got.LUNs, luns), err
		},
		NotStored: "The target's LUNs read back differently from lun_uuids.",
	})

	if mapped.Name != "" {
		r.setState(ctx, state, identity, mapped, versions, diags)
	}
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

	r.setState(ctx, &resp.State, resp.Identity, t, state, &resp.Diagnostics)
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

	c := r.data.Client
	name, iqn := state.Name.ValueString(), plan.IQN.ValueString()
	auth := chapFrom(plan, config, state, false)
	luns := wantedLUNs(ctx, plan, &resp.Diagnostics)

	// ModifyPlan refuses this when Terraform plans again at apply with every
	// version known; the check is repeated so that no write ever turns a
	// CHAP user on without a password.
	if (auth.AuthType >= 1 && state.CHAPUser.IsNull() && auth.Password.IsZero()) ||
		(auth.AuthType == 2 && state.MutualCHAPUser.IsNull() && auth.MutualPassword.IsZero()) {
		resp.Diagnostics.AddError("A CHAP password is needed", "Turning a CHAP user on needs its password, with a new version, so DSM gets a password with it.")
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

	// A managed mapping is authoritative: a change made in DSM after the
	// plan would be undone unseen, so the apply stops instead.
	if before := wantedLUNs(ctx, state, &resp.Diagnostics); luns != nil && before != nil && !slices.Equal(current.LUNs, before) {
		resp.Diagnostics.AddError("iSCSI target mapping changed after the plan",
			fmt.Sprintf("The LUNs target %q presents in DSM differ from the ones the plan was made against, so the apply stops instead of "+
				"undoing changes nobody reviewed. Run terraform plan again.", name))

		return
	}

	if !r.checkLUNs(ctx, luns, &resp.Diagnostics) {
		return
	}

	rotates := !auth.Password.IsZero() || !auth.MutualPassword.IsZero()

	// Password versions reach state only once DSM acknowledged them.
	versions := state

	if rotates || !targetMatches(current, iqn, auth) {
		writeErr := dsmiscsi.SetTarget(ctx, c, current, iqn, auth)

		var updated dsmiscsi.Target
		settled := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
			Summary: "Updating DSM iSCSI target",
			Err:     writeErr,
			Budget:  r.data.Budget(readBackBudget),
			Done: func(ctx context.Context) (bool, error) {
				t, found, err := dsmiscsi.FindTarget(ctx, c, name)
				if found {
					updated = t
				}

				// A password cannot be read back: a failed write that
				// carried one never counts as done.
				return found && targetMatches(t, iqn, auth) && (!rotates || writeErr == nil), err
			},
			NotStored: "The target's IQN or CHAP users read back differently from the configuration.",
		})

		if writeErr == nil {
			versions = plan
		} else if rotates {
			resp.Diagnostics.AddError("The CHAP password may not have changed",
				"DSM did not acknowledge the write that carried the new password. The prior version is kept, so the next apply sends it again.")
		}

		if updated.Name != "" {
			r.setState(ctx, &resp.State, resp.Identity, updated, versions, &resp.Diagnostics)
			current = updated
		}

		if !settled {
			return
		}
	} else {
		versions = plan
	}

	if luns == nil || slices.Equal(current.LUNs, luns) {
		r.setState(ctx, &resp.State, resp.Identity, current, versions, &resp.Diagnostics)
		return
	}

	r.settleLUNs(ctx, current, luns, versions, &resp.State, resp.Identity, &resp.Diagnostics)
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

	if current.Sessions > 0 {
		resp.Diagnostics.AddError("An initiator is connected to the iSCSI target",
			fmt.Sprintf("Target %q has %d connected session(s); deleting it would cut the initiators off their disks. Disconnect them "+
				"first, then apply again.", name, current.Sessions))

		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM iSCSI target",
		Err:     dsmiscsi.DeleteTarget(ctx, c, current),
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
	return !state.TargetID.IsNull() && !state.TargetID.IsUnknown() && t.ID != state.TargetID.ValueInt64()
}

func targetReplacedDetail(state iscsiTargetResourceModel, t dsmiscsi.Target) string {
	return kit.ReplacedDetail(targetKind, state.Name.ValueString(), "id", fmt.Sprint(t.ID), fmt.Sprint(state.TargetID.ValueInt64()))
}

// setState writes the observed target to state and identity. The password
// versions come from versions: the plan once DSM acknowledged the passwords,
// the prior state otherwise.
func (r *iscsiTargetResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, t dsmiscsi.Target,
	versions iscsiTargetResourceModel, diags *diag.Diagnostics,
) {
	user, mutual := types.StringNull(), types.StringNull()

	if t.AuthType != nil && *t.AuthType >= 1 {
		user = types.StringPointerValue(t.User)
	}

	if t.AuthType != nil && *t.AuthType == 2 {
		mutual = types.StringPointerValue(t.MutualUser)
	}

	luns, ds := types.SetValueFrom(ctx, types.StringType, t.LUNs)
	diags.Append(ds...)

	model := iscsiTargetResourceModel{
		ID:                          types.StringValue(t.Name),
		Name:                        types.StringValue(t.Name),
		IQN:                         types.StringPointerValue(t.IQN),
		CHAPUser:                    user,
		CHAPPasswordWO:              types.StringNull(),
		CHAPPasswordWOVersion:       versions.CHAPPasswordWOVersion,
		MutualCHAPUser:              mutual,
		MutualCHAPPasswordWO:        types.StringNull(),
		MutualCHAPPasswordWOVersion: versions.MutualCHAPPasswordWOVersion,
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

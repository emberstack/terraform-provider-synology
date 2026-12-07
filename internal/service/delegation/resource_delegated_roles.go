// Package delegation holds synology_delegated_roles: delegated administration
// roles of local users and groups.
package delegation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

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
	dsmdelegation "github.com/emberstack/terraform-provider-synology/internal/dsm/delegation"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*delegatedRolesResource)(nil)
	_ resource.ResourceWithImportState    = (*delegatedRolesResource)(nil)
	_ resource.ResourceWithIdentity       = (*delegatedRolesResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*delegatedRolesResource)(nil)
	_ resource.ResourceWithValidateConfig = (*delegatedRolesResource)(nil)
)

// NewDelegatedRolesResource returns the synology_delegated_roles resource.
func NewDelegatedRolesResource() resource.Resource {
	return &delegatedRolesResource{}
}

type delegatedRolesResource struct {
	data *kit.ProviderData
}

type delegatedRolesResourceModel struct {
	ID            types.String `tfsdk:"id"`
	PrincipalType types.String `tfsdk:"principal_type"`
	Name          types.String `tfsdk:"name"`
	Roles         types.Set    `tfsdk:"roles"`
	PrincipalID   types.Int64  `tfsdk:"principal_id"`
}

type delegatedRolesIdentityModel struct {
	PrincipalType types.String `tfsdk:"principal_type"`
	Name          types.String `tfsdk:"name"`
}

func (r *delegatedRolesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_delegated_roles"
}

func (r *delegatedRolesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The delegated administration roles of one local user or group (Control Panel > User & Group > Delegation): " +
			"limited administrative rights without membership of `administrators`. It is authoritative for that principal. " +
			"Creating refuses a principal that already holds roles (import it instead). Destroying the resource removes every " +
			"role the principal holds, because a delegated right left behind is an administrative grant nobody manages. " +
			"`administrators`, its members, `admin`, `guest` and the provider's own account are refused. DSM drops the roles " +
			"of a deleted principal, so the resource is bound to the principal's ID (`principal_id`), not only its name.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<principal_type>:<name>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"principal_type": schema.StringAttribute{
				Description:   "`user` or `group`.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Description:   "The local user or group, which must exist.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"roles": schema.SetAttribute{
				Description: "The roles: `local_account` (manage local users and groups), `directory_account` (manage directory " +
					"accounts), `shared_folder` (manage shared folders), `login` (access control: sign-in and blocking), " +
					"`system_monitoring` (monitor the system) and `service` (service maintenance). An empty set removes every role.",
				ElementType: types.StringType,
				Required:    true,
			},
			"principal_id": schema.Int64Attribute{
				Description: "The user's uid or the group's gid. When DSM lists the principal with another ID, it was deleted and " +
					"created again outside Terraform, and DSM dropped the old one's roles: the resource leaves state with a warning, " +
					"and the next plan shows creating the roles for the new principal. An apply whose plan was made before the " +
					"change is refused.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseNonNullStateForUnknown()},
			},
		},
	}
}

func (r *delegatedRolesResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"principal_type": identityschema.StringAttribute{Description: "`user` or `group`.", RequiredForImport: true},
			"name":           identityschema.StringAttribute{Description: "The local user or group.", RequiredForImport: true},
		},
	}
}

func (r *delegatedRolesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *delegatedRolesResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config delegatedRolesResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if t := config.PrincipalType; !t.IsNull() && !t.IsUnknown() && t.ValueString() != dsmdelegation.TypeUser && t.ValueString() != dsmdelegation.TypeGroup {
		resp.Diagnostics.AddAttributeError(path.Root("principal_type"), "Invalid principal_type", fmt.Sprintf("principal_type must be \"user\" or \"group\"; got %q.", t.ValueString()))
	}

	if config.Roles.IsNull() || config.Roles.IsUnknown() {
		return
	}

	var roles []types.String
	resp.Diagnostics.Append(config.Roles.ElementsAs(ctx, &roles, false)...)

	for _, role := range roles {
		if !role.IsUnknown() && !slices.Contains(dsmdelegation.KnownRoles, role.ValueString()) {
			resp.Diagnostics.AddAttributeError(path.Root("roles"), "Unknown role",
				fmt.Sprintf("%q is not a DSM role; use one of %s. DSM stores any name it is sent, so the provider refuses unknown ones.",
					role.ValueString(), strings.Join(dsmdelegation.KnownRoles, ", ")))
		}
	}
}

// refusal returns an error for a principal the provider never delegates to.
// Names compare case-insensitively, so the check errs towards refusing.
func (r *delegatedRolesResource) refusal(typ, name string) diag.Diagnostics {
	var diags diag.Diagnostics

	refuse := func(why string) {
		diags.AddAttributeError(path.Root("name"), "Roles are not delegated to this principal", fmt.Sprintf("%q %s.", name, why))
	}

	switch {
	case typ == dsmdelegation.TypeGroup && strings.EqualFold(name, "administrators"):
		refuse("already holds every administrative right")
	case typ == dsmdelegation.TypeUser && (strings.EqualFold(name, "admin") || strings.EqualFold(name, "guest")):
		refuse("is a built-in DSM account; DSM's own dialog does not delegate to it")
	case typ == dsmdelegation.TypeUser && r.data != nil && r.data.Client != nil && dsmuser.IsSessionUser(r.data.Client, name):
		refuse("is the account the provider signs in with, a member of administrators")
	}

	return diags
}

func (r *delegatedRolesResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan delegatedRolesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.PrincipalType.IsUnknown() || plan.Name.IsUnknown() {
		return
	}

	resp.Diagnostics.Append(r.refusal(plan.PrincipalType.ValueString(), plan.Name.ValueString())...)
}

// findPrincipal returns the uid or gid of the principal, deciding absence
// from the complete user or group list: DSM's own "no such principal" answer
// is ambiguous.
func findPrincipal(ctx context.Context, c *client.Client, typ, name string) (int64, bool, error) {
	if typ == dsmdelegation.TypeGroup {
		g, found, err := dsmgroup.Find(ctx, c, name)
		if err != nil || !found {
			return 0, found, err
		}

		return *g.GID, true, nil
	}

	u, found, err := dsmuser.Find(ctx, c, name)
	if err != nil || !found {
		return 0, found, err
	}

	return *u.UID, true, nil
}

// replaced reports whether DSM's principal carries another ID than state:
// same name, another account. State without an ID (import, or written
// before the attribute existed) binds on the next read.
func replaced(state delegatedRolesResourceModel, id int64) bool {
	return !state.PrincipalID.IsNull() && !state.PrincipalID.IsUnknown() && state.PrincipalID.ValueInt64() != id
}

// idName is what DSM calls a principal's ID.
func idName(typ string) string {
	if typ == dsmdelegation.TypeGroup {
		return "gid"
	}

	return "uid"
}

// replacedSummary heads the diagnostics about a replaced principal.
func replacedSummary(typ string) string {
	if typ == dsmdelegation.TypeGroup {
		return "Group was replaced outside Terraform"
	}

	return "User was replaced outside Terraform"
}

// administrator reports whether a user is a member of administrators, which
// DSM's dialog refuses to delegate to.
func administrator(ctx context.Context, c *client.Client, typ, name string) (bool, error) {
	if typ != dsmdelegation.TypeUser {
		return false, nil
	}

	members, err := dsmgroup.Members(ctx, c, "administrators")
	if err != nil {
		return false, err
	}

	return slices.ContainsFunc(members, func(m string) bool { return strings.EqualFold(m, name) }), nil
}

// readRoles reads the principal's ID and roles, and found=false when the
// principal is gone.
func readRoles(ctx context.Context, c *client.Client, typ, name string) ([]string, int64, bool, error) {
	id, found, err := findPrincipal(ctx, c, typ, name)
	if err != nil || !found {
		return nil, 0, found, err
	}

	roles, err := dsmdelegation.Get(ctx, c, typ, name)

	return roles, id, err == nil, err
}

func (r *delegatedRolesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan delegatedRolesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	typ, name := plan.PrincipalType.ValueString(), plan.Name.ValueString()

	want, diags := roleList(ctx, plan.Roles)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(r.refusal(typ, name)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	have, id, found, err := readRoles(ctx, c, typ, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM delegated roles before create", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "No such "+typ, fmt.Sprintf("DSM has no local %s named exactly %q.", typ, name))
		return
	}

	if len(have) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "The principal already holds roles",
			fmt.Sprintf("The %s %q already holds %s. The provider never adopts delegated roles; import them with an import block instead.",
				typ, name, strings.Join(have, ", ")))
		return
	}

	r.write(ctx, typ, name, id, have, want, &resp.State, resp.Identity, &resp.Diagnostics, "Delegating DSM roles")
}

func (r *delegatedRolesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state delegatedRolesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	typ, name := state.PrincipalType.ValueString(), state.Name.ValueString()

	if typ != dsmdelegation.TypeUser && typ != dsmdelegation.TypeGroup {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("principal_type must be \"user\" or \"group\"; got %q.", typ))
		return
	}

	roles, id, found, err := readRoles(ctx, r.data.Client, typ, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM delegated roles", err)
		return
	}

	if found && replaced(state, id) {
		resp.Diagnostics.AddWarning(replacedSummary(typ),
			fmt.Sprintf("DSM's %s %q has %s %d, but state has %d: it was deleted and created again, and DSM dropped the old one's roles. "+
				"They are forgotten, and the next plan shows creating the configured roles for the new %s.",
				typ, name, idName(typ), id, state.PrincipalID.ValueInt64(), typ))
	}

	if !found || replaced(state, id) {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, delegatedRolesIdentityModel{PrincipalType: state.PrincipalType, Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	setRolesState(ctx, &resp.State, resp.Identity, typ, name, id, roles, &resp.Diagnostics)
}

func (r *delegatedRolesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state delegatedRolesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	typ, name := state.PrincipalType.ValueString(), state.Name.ValueString()

	want, diags := roleList(ctx, plan.Roles)
	resp.Diagnostics.Append(diags...)
	prior, diags := roleList(ctx, state.Roles)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(r.refusal(typ, name)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	have, id, found, err := readRoles(ctx, c, typ, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM delegated roles before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Principal was deleted outside Terraform", fmt.Sprintf("DSM has no local %s named %q any more.", typ, name))
		return
	}

	if replaced(state, id) {
		resp.Diagnostics.AddError(replacedSummary(typ), replacedDetail(typ, name, id, state.PrincipalID.ValueInt64()))
		return
	}

	if !slices.Equal(have, prior) {
		resp.Diagnostics.AddError("Roles changed after the plan",
			fmt.Sprintf("The roles of the %s %q in DSM differ from the ones this plan was made against, so applying it would overwrite "+
				"a change nobody reviewed. Run terraform plan again.", typ, name))
		return
	}

	r.write(ctx, typ, name, id, have, want, &resp.State, resp.Identity, &resp.Diagnostics, "Updating DSM delegated roles")
}

// replacedDetail explains an apply refused because the principal was
// replaced after the plan was made.
func replacedDetail(typ, name string, inDSM, inState int64) string {
	return fmt.Sprintf("DSM's %s %q has %s %d, but state has %d: it was deleted and created again outside Terraform after the plan "+
		"was made, and DSM dropped the old one's roles. The provider will not give the new %s roles in a plan made for the old one. "+
		"Run terraform plan again: the refresh forgets the old roles, and the plan shows creating them for the new %s.",
		typ, name, idName(typ), inDSM, inState, typ, typ)
}

// write makes the principal hold want: one set with the difference, then a
// read-back. State takes the last read, also after a failed write.
func (r *delegatedRolesResource) write(ctx context.Context, typ, name string, id int64, have, want []string, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics, summary string) {
	c := r.data.Client

	admin, err := administrator(ctx, c, typ, name)
	if err != nil {
		kit.AddError(diags, "Reading DSM administrators", err)
		return
	}

	if admin {
		diags.AddAttributeError(path.Root("name"), "Roles are not delegated to this principal",
			fmt.Sprintf("%q is a member of administrators and already holds every administrative right.", name))
		return
	}

	var add, remove []string
	for _, role := range want {
		if !slices.Contains(have, role) {
			add = append(add, role)
		}
	}

	for _, role := range have {
		if !slices.Contains(want, role) {
			remove = append(remove, role)
		}
	}

	last := have

	if len(add) > 0 || len(remove) > 0 {
		kit.Settle(ctx, diags, kit.Write{
			Summary: summary,
			Err:     dsmdelegation.Set(ctx, c, typ, name, add, remove),
			Budget:  r.data.Budget(readBackBudget),
			Done: func(ctx context.Context) (bool, error) {
				roles, err := dsmdelegation.Get(ctx, c, typ, name)
				if err != nil {
					return false, err
				}

				last = roles

				return slices.Equal(roles, want), nil
			},
			NotStored: fmt.Sprintf("The roles of the %s %q read back differently from the configuration.", typ, name),
		})
	}

	setRolesState(ctx, state, identity, typ, name, id, last, diags)
}

func (r *delegatedRolesResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state delegatedRolesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	typ, name := state.PrincipalType.ValueString(), state.Name.ValueString()
	c := r.data.Client

	have, id, found, err := readRoles(ctx, c, typ, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM delegated roles before delete", err)
		return
	}

	// DSM drops a deleted principal's roles: those of one created again
	// under the name are someone else's.
	if found && replaced(state, id) {
		resp.Diagnostics.AddWarning(replacedSummary(typ),
			fmt.Sprintf("DSM's %s %q has %s %d, but state has %d: it was deleted and created again outside Terraform, and DSM dropped "+
				"the roles Terraform managed. The new %s's roles are left as they are.", typ, name, idName(typ), id, state.PrincipalID.ValueInt64(), typ))

		return
	}

	if !found || len(have) == 0 {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Removing DSM delegated roles",
		Err:     dsmdelegation.Set(ctx, c, typ, name, nil, have),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			roles, _, found, err := readRoles(ctx, c, typ, name)
			return err == nil && (!found || len(roles) == 0), err
		},
		NotStored: fmt.Sprintf("The %s %q still holds delegated roles.", typ, name),
	})
}

func (r *delegatedRolesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	typ, name := "", ""

	if req.ID != "" {
		var ok bool
		if typ, name, ok = strings.Cut(req.ID, ":"); !ok || name == "" {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("The import ID is <principal_type>:<name>, such as user:alice; got %q.", req.ID))
			return
		}
	} else if req.Identity != nil {
		var identity delegatedRolesIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}

		typ, name = identity.PrincipalType.ValueString(), identity.Name.ValueString()
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("principal_type"), types.StringValue(typ))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), types.StringValue(name))...)
}

func setRolesState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, typ, name string, id int64, roles []string, diags *diag.Diagnostics) {
	if roles == nil {
		roles = []string{}
	}

	set, d := types.SetValueFrom(ctx, types.StringType, roles)
	diags.Append(d...)

	diags.Append(state.Set(ctx, delegatedRolesResourceModel{
		ID:            types.StringValue(typ + ":" + name),
		PrincipalType: types.StringValue(typ),
		Name:          types.StringValue(name),
		Roles:         set,
		PrincipalID:   types.Int64Value(id),
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, delegatedRolesIdentityModel{PrincipalType: types.StringValue(typ), Name: types.StringValue(name)})...)
	}
}

// roleList reads a known set of roles, sorted as dsmdelegation.Get returns
// them.
func roleList(ctx context.Context, s types.Set) ([]string, diag.Diagnostics) {
	var roles []string
	diags := s.ElementsAs(ctx, &roles, false)
	slices.Sort(roles)

	if roles == nil {
		roles = []string{}
	}

	return roles, diags
}

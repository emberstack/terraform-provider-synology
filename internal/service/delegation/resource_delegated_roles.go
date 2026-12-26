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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmdelegation "github.com/emberstack/terraform-provider-synology/internal/dsm/delegation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/principal"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*delegatedRolesResource)(nil)
	_ resource.ResourceWithImportState    = (*delegatedRolesResource)(nil)
	_ resource.ResourceWithIdentity       = (*delegatedRolesResource)(nil)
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
			"DSM drops the roles of a deleted principal, so the resource is bound to the principal's ID (`principal_id`), not " +
			"only its name.",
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
				Description: "The roles, by ID. DSM 7.4.1 ships `local_account` (manage local users and groups), `directory_account` " +
					"(manage directory accounts), `shared_folder` (manage shared folders), `login` (access control: sign-in and " +
					"blocking), `system_monitoring` (monitor the system) and `service` (service maintenance). Any other ID is sent as " +
					"it is, for a DSM that has more. An empty set removes every role.",
				ElementType: types.StringType,
				Required:    true,
			},
			"principal_id": principal.IDAttribute("roles"),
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

	kit.CheckOneOf(&resp.Diagnostics, path.Root("principal_type"), kit.StringPtr(config.PrincipalType), principal.TypeUser, principal.TypeGroup)

	if !kit.Known(config.Roles) {
		return
	}

	var roles []types.String
	resp.Diagnostics.Append(config.Roles.ElementsAs(ctx, &roles, false)...)

	for _, role := range roles {
		if !role.IsUnknown() && role.ValueString() == "" {
			resp.Diagnostics.AddAttributeError(path.Root("roles"), "Empty role", "A role is named by its ID, such as shared_folder.")
		}
	}
}

// readRoles reads the principal's ID and roles, and found=false when the
// principal is gone.
func readRoles(ctx context.Context, c *client.Client, typ, name string) ([]string, int64, bool, error) {
	id, found, err := principal.FindID(ctx, c, typ, name)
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

	want := kit.SetStrings(ctx, plan.Roles, &resp.Diagnostics)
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

	last := r.write(ctx, typ, name, have, want, "Delegating DSM roles", &resp.Diagnostics)
	setRolesState(ctx, &resp.State, resp.Identity, typ, name, id, last, &resp.Diagnostics)
}

func (r *delegatedRolesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state delegatedRolesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	typ, name := state.PrincipalType.ValueString(), state.Name.ValueString()

	roles, id, found, err := readRoles(ctx, r.data.Client, typ, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM delegated roles", err)
		return
	}

	p := principal.Principal{Type: typ, Name: name, ID: id}
	replaced := found && p.Replaced(state.PrincipalID)

	if replaced {
		resp.Diagnostics.Append(p.ForgottenWarning(state.PrincipalID, "roles"))
	}

	if !found || replaced {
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

	want := kit.SetStrings(ctx, plan.Roles, &resp.Diagnostics)
	prior := kit.SetStrings(ctx, state.Roles, &resp.Diagnostics)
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

	if p := (principal.Principal{Type: typ, Name: name, ID: id}); p.Replaced(state.PrincipalID) {
		resp.Diagnostics.Append(p.ChangedAfterPlanError(state.PrincipalID, "roles"))
		return
	}

	if !slices.Equal(have, prior) {
		resp.Diagnostics.AddError("Roles changed after the plan",
			fmt.Sprintf("The roles of the %s %q in DSM differ from the ones this plan was made against, so applying it would overwrite "+
				"a change nobody reviewed. Run terraform plan again.", typ, name))
		return
	}

	last := r.write(ctx, typ, name, have, want, "Updating DSM delegated roles", &resp.Diagnostics)
	setRolesState(ctx, &resp.State, resp.Identity, typ, name, id, last, &resp.Diagnostics)
}

// write makes the principal hold want: one set with the difference, then a
// read-back. It returns the roles last read, also after a failed write: that is
// what state takes.
func (r *delegatedRolesResource) write(ctx context.Context, typ, name string, have, want []string, summary string, diags *diag.Diagnostics) []string {
	c := r.data.Client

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

	return last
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
	if p := (principal.Principal{Type: typ, Name: name, ID: id}); found && p.Replaced(state.PrincipalID) {
		resp.Diagnostics.Append(p.LeftAloneWarning(state.PrincipalID, "roles"))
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
		if typ, name, ok = strings.Cut(req.ID, ":"); !ok {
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

	if !principal.ValidType(typ) || name == "" {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("principal_type must be \"user\" or \"group\", and name the user or group; got %q and %q.", typ, name))
		return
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

// Package group holds synology_group and synology_groups: local DSM groups.
package group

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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure   = (*groupResource)(nil)
	_ resource.ResourceWithImportState = (*groupResource)(nil)
	_ resource.ResourceWithIdentity    = (*groupResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*groupResource)(nil)
)

// NewGroupResource returns the synology_group resource.
func NewGroupResource() resource.Resource {
	return &groupResource{}
}

type groupResource struct {
	data *kit.ProviderData
}

type groupResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	GID         types.Int64  `tfsdk:"gid"`

	DeletionProtection types.Bool `tfsdk:"deletion_protection"`
}

type groupIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *groupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (r *groupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A local DSM group (Control Panel > User & Group > Group). Membership is managed by `synology_group_members`. " +
			"Creating refuses a group that already exists (import it instead), renaming is refused, the built-in groups " +
			"`administrators`, `users` and `http` are never deleted, and `deletion_protection` guards the rest.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The group name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Group name. Changing it is refused: replacing a group would drop its members and every shared-folder permission that names it.",
				Required:    true,
			},
			"description": schema.StringAttribute{
				Description: "Description. Defaults to empty.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"gid": schema.Int64Attribute{
				Description:   "Group ID DSM assigned. The provider refuses to change or delete a group whose ID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to delete the group. Defaults to true, because deleting a group removes it from " +
					"every shared-folder permission, application privilege, speed limit and delegated role that names it, and a group " +
					"created again under the same name gets none of them back. Changing it alone writes nothing to DSM.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
		},
	}
}

func (r *groupResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				Description:       "Group name.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *groupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *groupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}

	var state groupResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.Plan.Raw.IsNull() {
		resp.Diagnostics.Append(deleteRefusal(state)...)

		return
	}

	var plan groupResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.Name.IsUnknown() && plan.Name.ValueString() != state.Name.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Renaming a group is not supported",
			fmt.Sprintf("Changing name from %q to %q would delete the group and create another, dropping its members and every shared-folder permission that names it. "+
				"Rename it in DSM and import it under the new name, or declare a new resource.", state.Name.ValueString(), plan.Name.ValueString()))
	}
}

func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name, description := plan.Name.ValueString(), plan.Description.ValueString()

	_, exists, err := dsmgroup.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM groups before create", err)
		return
	}

	if exists {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Group already exists",
			fmt.Sprintf("DSM already has a local group named %q. The provider never adopts an existing group; import it with an import block instead.", name))
		return
	}

	if err := dsmgroup.Create(ctx, c, name, description); err != nil {
		// A refusal created nothing of ours. Whatever exists under this name
		// now belongs to someone else: report it, never take it over.
		switch {
		case client.ErrorCode(err) == dsmgroup.CodeExists:
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Group already exists",
				fmt.Sprintf("A local group named %q appeared in DSM while this one was being created. The provider never adopts an existing group; import it with an import block instead.", name))
		case !client.OutcomeUnknown(err):
			kit.AddError(&resp.Diagnostics, "Creating DSM group", err)
		default:
			// The outcome is unknown: read instead of sending the create
			// again.
			if g, found, readErr := dsmgroup.Find(ctx, c, name); readErr == nil && found {
				setGroupState(ctx, &resp.State, resp.Identity, g, plan.DeletionProtection, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, "group", name, plan.DeletionProtection.ValueBool())
			}

			kit.AddError(&resp.Diagnostics, "Creating DSM group", err)
		}

		return
	}

	var created dsmgroup.Group
	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		g, found, err := dsmgroup.Find(ctx, c, name)
		created = g
		return found, err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, "group", name, err)
		return
	}

	if !converged {
		resp.Diagnostics.AddError("DSM accepted the create, but the group did not appear",
			fmt.Sprintf("No local group named exactly %q appeared. If DSM stored it under a different name, remove it in Control Panel > User & Group.", name))
		return
	}

	setGroupState(ctx, &resp.State, resp.Identity, created, plan.DeletionProtection, &resp.Diagnostics)

	if created.Description == nil || *created.Description != description {
		kit.NotStored(&resp.Diagnostics, "group", "description", plan.DeletionProtection.ValueBool())
	}
}

func (r *groupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	g, found, err := dsmgroup.Find(ctx, r.data.Client, state.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group", err)
		return
	}

	if !found {
		// The framework wants an identity even for a removed resource.
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, groupIdentityModel{Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)
		return
	}

	if replaced(state, g) {
		resp.Diagnostics.AddError("Group was replaced outside Terraform", replacedDetail(state, g))
		return
	}

	// Import, and state written before the attribute existed, leave
	// deletion_protection null; such a group is protected.
	protection := state.DeletionProtection
	if protection.IsNull() || protection.IsUnknown() {
		protection = types.BoolValue(true)
	}

	setGroupState(ctx, &resp.State, resp.Identity, g, protection, &resp.Diagnostics)
}

func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state groupResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name, description := state.Name.ValueString(), plan.Description.ValueString()

	current, found, err := dsmgroup.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Group was deleted outside Terraform", fmt.Sprintf("DSM has no group named %q any more. Refresh, and Terraform plans to create it again.", name))
		return
	}

	if replaced(state, current) {
		resp.Diagnostics.AddError("Group was replaced outside Terraform", replacedDetail(state, current))
		return
	}

	// Only deletion_protection changed: DSM has nothing to store.
	if current.Description != nil && *current.Description == description {
		setGroupState(ctx, &resp.State, resp.Identity, current, plan.DeletionProtection, &resp.Diagnostics)
		return
	}

	var updated dsmgroup.Group
	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM group",
		Err:     dsmgroup.Set(ctx, c, name, description),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			g, found, err := dsmgroup.Find(ctx, c, name)
			if found {
				updated = g
			}

			return found && g.Description != nil && *g.Description == description, err
		},
		NotStored: "The description reads back differently from the configuration.",
	})

	if updated.Name != nil {
		setGroupState(ctx, &resp.State, resp.Identity, updated, plan.DeletionProtection, &resp.Diagnostics)
	}
}

func (r *groupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state groupResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	if diags := deleteRefusal(state); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}

	current, found, err := dsmgroup.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group before delete", err)
		return
	}

	if !found {
		return
	}

	if replaced(state, current) {
		resp.Diagnostics.AddError("Group was replaced outside Terraform", replacedDetail(state, current))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM group",
		Err:     dsmgroup.Delete(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmgroup.Find(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmgroup.CodeNotFound },
		NotStored:   fmt.Sprintf("Group %q is still listed.", name),
	})
}

func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}

// builtIn reports the groups DSM relies on, compared case-insensitively so the
// guard errs towards refusing.
func builtIn(name string) bool {
	return dsmgroup.BuiltIn[strings.ToLower(name)]
}

// deleteRefusal returns an error when the group must not be deleted. State
// written before deletion_protection existed holds null, which protects.
func deleteRefusal(state groupResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	name := state.Name.ValueString()

	switch {
	case builtIn(name):
		diags.AddError("Built-in group is never deleted", builtInDetail(name))
	case state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool():
		diags.AddError("Deletion protection is on", kit.ProtectionDetail("group", name)+
			" Deleting a group removes it from every permission, privilege, speed limit and delegated role that names it.")
	}

	return diags
}

func builtInDetail(name string) string {
	return fmt.Sprintf("DSM relies on the group %q, so the provider does not delete it. Remove it from Terraform with a removed block "+
		"(lifecycle { destroy = false }) instead.", name)
}

// replaced reports whether DSM's group carries a different gid from the one in
// state: same name, different object.
func replaced(state groupResourceModel, g dsmgroup.Group) bool {
	return !state.GID.IsNull() && !state.GID.IsUnknown() && *g.GID != state.GID.ValueInt64()
}

func replacedDetail(state groupResourceModel, g dsmgroup.Group) string {
	return kit.ReplacedDetail("group", state.Name.ValueString(), "gid", strconv.FormatInt(*g.GID, 10), strconv.FormatInt(state.GID.ValueInt64(), 10))
}

// setGroupState writes the observed group to state and identity. dsmgroup.Find
// only returns a group with its name and gid.
func setGroupState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, g dsmgroup.Group, protection types.Bool, diags *diag.Diagnostics) {
	description := ""
	if g.Description != nil {
		description = *g.Description
	}

	diags.Append(state.Set(ctx, groupResourceModel{
		ID:          types.StringValue(*g.Name),
		Name:        types.StringValue(*g.Name),
		Description: types.StringValue(description),
		GID:         types.Int64Value(*g.GID),

		DeletionProtection: protection,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, groupIdentityModel{Name: types.StringValue(*g.Name)})...)
	}
}

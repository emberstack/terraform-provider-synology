package group

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure   = (*groupMembersResource)(nil)
	_ resource.ResourceWithImportState = (*groupMembersResource)(nil)
	_ resource.ResourceWithIdentity    = (*groupMembersResource)(nil)
)

// NewGroupMembersResource returns the synology_group_members resource.
func NewGroupMembersResource() resource.Resource {
	return &groupMembersResource{}
}

type groupMembersResource struct {
	data *kit.ProviderData
}

type groupMembersResourceModel struct {
	ID         types.String `tfsdk:"id"`
	Group      types.String `tfsdk:"group"`
	Members    types.Set    `tfsdk:"members"`
	GroupGID   types.Int64  `tfsdk:"group_gid"`
	MemberUIDs types.Map    `tfsdk:"member_uids"`
}

type groupMembersIdentityModel struct {
	Group types.String `tfsdk:"group"`
}

func (r *groupMembersResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group_members"
}

func (r *groupMembersResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The complete set of local users in one local group (Control Panel > User & Group > Group > Members). It is " +
			"authoritative: a member DSM has that the configuration does not list is removed. Creating refuses to remove members " +
			"the group already has, because the plan of a new resource cannot show them; import the resource to take them over. " +
			"Destroying the resource leaves the members in DSM as they are. " +
			"Changing the membership of the built-in `users` group has not been verified on a DSM: the group holds every local user, " +
			"and DSM may ignore the change. " +
			"The group is bound to its gid (`group_gid`) and the members to their uids (`member_uids`), not only their names.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The group name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"group": schema.StringAttribute{
				Description:   "The local group. Changing it forgets the membership of the old group, leaving it in DSM, and manages the new one.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"members": schema.SetAttribute{
				Description: "The local users in the group. Every one must exist in DSM. An empty set removes every member.",
				ElementType: types.StringType,
				Required:    true,
			},
			"group_gid": schema.Int64Attribute{
				Description: "The group's ID. When DSM lists the group with another ID, it was deleted and created again outside " +
					"Terraform: the resource leaves state with a warning, and the next plan manages the new group.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"member_uids": schema.MapAttribute{
				Description: "The uid of each member, keyed by name. When DSM lists one of them with another uid, the user was " +
					"deleted and created again outside Terraform, and DSM took the old one out of the group: the resource leaves " +
					"state with a warning, and the next plan shows creating the membership again for the new user. An apply whose " +
					"plan was made before the change is refused.",
				ElementType: types.Int64Type,
				Computed:    true,
			},
		},
	}
}

func (r *groupMembersResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"group": identityschema.StringAttribute{
				Description:       "The local group.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *groupMembersResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// groupMembership is a group and its members as DSM shows them, with the uid
// of every local user.
type groupMembership struct {
	group   dsmgroup.Group
	members []string
	uids    map[string]int64
}

// readMembers reads every local user's uid, finds the group by name, from
// the complete list, and reads its members.
func readMembers(ctx context.Context, c *client.Client, name string) (groupMembership, bool, error) {
	users, err := dsmuser.List(ctx, c)
	if err != nil {
		return groupMembership{}, false, err
	}

	uids := map[string]int64{}

	for _, u := range users {
		if u.Name != nil && u.UID != nil {
			uids[*u.Name] = *u.UID
		}
	}

	g, found, err := dsmgroup.Find(ctx, c, name)
	if err != nil || !found {
		return groupMembership{}, found, err
	}

	members, err := dsmgroup.Members(ctx, c, name)
	if err != nil {
		return groupMembership{}, false, err
	}

	slices.Sort(members)

	return groupMembership{group: g, members: members, uids: uids}, true, nil
}

// replacedMembers returns, sorted, the members state binds to a uid DSM now
// lists under another: users deleted and created again under the name. An
// import leaves state without uids until the next read binds them.
func replacedMembers(ctx context.Context, state groupMembersResourceModel, observed groupMembership, diags *diag.Diagnostics) []string {
	if !kit.Known(state.MemberUIDs) {
		return nil
	}

	var bound map[string]int64
	diags.Append(state.MemberUIDs.ElementsAs(ctx, &bound, false)...)

	var out []string

	for name, uid := range bound {
		if now, ok := observed.uids[name]; ok && now != uid {
			out = append(out, fmt.Sprintf("%q (uid %d, state has %d)", name, now, uid))
		}
	}

	slices.Sort(out)

	return out
}

func (r *groupMembersResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupMembersResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := plan.Group.ValueString()

	wanted := kit.SetStrings(ctx, plan.Members, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	defer dsm.Serialize(c, "SYNO.Core.Group.Member:"+name)()

	observed, found, err := readMembers(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group members before create", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("group"), "No such group",
			fmt.Sprintf("DSM has no local group named exactly %q. Create it first, for example with synology_group.", name))
		return
	}

	// Never adopt: the plan of a new resource cannot show members it would
	// remove.
	var unlisted []string
	for _, m := range observed.members {
		if !slices.Contains(wanted, m) {
			unlisted = append(unlisted, m)
		}
	}

	if len(unlisted) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("members"), "The group has members the configuration does not list",
			fmt.Sprintf("Group %q already has %s. Creating this resource would remove them unseen; add them to members, or import "+
				"the resource with an import block to see them in the plan.", name, quoteList(unlisted)))
		return
	}

	last, ours := r.write(ctx, name, observed, wanted, "Creating DSM group members", &resp.Diagnostics)
	if ours {
		setMembersState(ctx, &resp.State, resp.Identity, last, &resp.Diagnostics)
	}
}

func (r *groupMembersResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupMembersResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Group.ValueString()

	observed, found, err := readMembers(ctx, r.data.Client, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group members", err)
		return
	}

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, groupMembersIdentityModel{Group: state.Group})...)
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	if kit.Known(state.GroupGID) && *observed.group.GID != state.GroupGID.ValueInt64() {
		resp.Diagnostics.AddWarning("Group was replaced outside Terraform",
			fmt.Sprintf("DSM's group %q has gid %d, but state has %d: it was deleted and created again. The membership of the old "+
				"group is forgotten, and the next plan manages the new group's members.", name, *observed.group.GID, state.GroupGID.ValueInt64()))
		resp.State.RemoveResource(ctx)

		return
	}

	if gone := replacedMembers(ctx, state, observed, &resp.Diagnostics); len(gone) > 0 {
		resp.Diagnostics.AddWarning("User was replaced outside Terraform",
			fmt.Sprintf("DSM lists the users %s under another uid: deleted and created again, and DSM took the old ones out of group %q. "+
				"The membership is forgotten, and the next plan shows creating it again for the new users.", strings.Join(gone, ", "), name))
		resp.State.RemoveResource(ctx)

		return
	}

	setMembersState(ctx, &resp.State, resp.Identity, observed, &resp.Diagnostics)
}

func (r *groupMembersResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state groupMembersResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	name := state.Group.ValueString()

	wanted := kit.SetStrings(ctx, plan.Members, &resp.Diagnostics)

	prior := kit.SetStrings(ctx, state.Members, &resp.Diagnostics)

	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	defer dsm.Serialize(c, "SYNO.Core.Group.Member:"+name)()

	observed, found, err := readMembers(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group members before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Group was deleted outside Terraform", fmt.Sprintf("DSM has no group named %q any more.", name))
		return
	}

	if *observed.group.GID != state.GroupGID.ValueInt64() {
		resp.Diagnostics.AddError("Group was replaced outside Terraform", kit.ReplacedDetail("group", name, "gid",
			strconv.FormatInt(*observed.group.GID, 10), strconv.FormatInt(state.GroupGID.ValueInt64(), 10)))
		return
	}

	if gone := replacedMembers(ctx, state, observed, &resp.Diagnostics); len(gone) > 0 {
		resp.Diagnostics.AddError("User was replaced outside Terraform",
			fmt.Sprintf("DSM lists the users %s under another uid: deleted and created again outside Terraform after the plan was made, "+
				"and DSM took the old ones out of group %q. The provider will not add the new users in a plan made for the old ones. Run "+
				"terraform plan again: the refresh forgets the membership, and the plan shows creating it again.", strings.Join(gone, ", "), name))
		return
	}

	slices.Sort(prior)
	if !slices.Equal(observed.members, prior) {
		resp.Diagnostics.AddError("Members changed after the plan",
			fmt.Sprintf("The members of group %q in DSM differ from the ones this plan was made against, so applying it would overwrite "+
				"a change nobody reviewed. Run terraform plan again.", name))
		return
	}

	last, _ := r.write(ctx, name, observed, wanted, "Updating DSM group members", &resp.Diagnostics)
	setMembersState(ctx, &resp.State, resp.Identity, last, &resp.Diagnostics)
}

// write makes wanted the group's members: it checks every name against DSM's
// users, sends one change with the difference, and reads DSM back. It returns
// the membership it read last, also after a failed write, and whether there is
// one to save for a new resource: false when nothing was sent because of an
// error, or when DSM refused the change or lost it and still shows the members
// it had.
func (r *groupMembersResource) write(ctx context.Context, name string, observed groupMembership, wanted []string, summary string, diags *diag.Diagnostics) (last groupMembership, ours bool) {
	c := r.data.Client

	var unknown []string
	for _, m := range wanted {
		if _, ok := observed.uids[m]; !ok {
			unknown = append(unknown, m)
		}
	}

	if len(unknown) > 0 {
		diags.AddAttributeError(path.Root("members"), "No such user",
			fmt.Sprintf("DSM has no local user named exactly %s. DSM ignores unknown names, so the provider refuses them.", quoteList(unknown)))

		return observed, false
	}

	var add, remove []string
	for _, m := range wanted {
		if !slices.Contains(observed.members, m) {
			add = append(add, m)
		}
	}

	for _, m := range observed.members {
		if !slices.Contains(wanted, m) {
			remove = append(remove, m)
		}
	}

	if len(add) == 0 && len(remove) == 0 {
		return observed, true
	}

	last = observed
	sorted := slices.Sorted(slices.Values(wanted))
	writeErr := dsmgroup.ChangeMembers(ctx, c, name, add, remove)

	kit.Settle(ctx, diags, kit.Write{
		Summary: summary,
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			now, found, err := readMembers(ctx, c, name)
			if err != nil || !found {
				return false, err
			}

			last = now

			return slices.Equal(now.members, sorted), nil
		},
		NotStored: fmt.Sprintf("The members of group %q read back differently from the configuration.", name),
	})

	return last, writeErr == nil || !slices.Equal(last.members, observed.members)
}

func (r *groupMembersResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state groupMembersResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.AddWarning("Group members left in DSM",
		fmt.Sprintf("The members of group %q are no longer managed by Terraform. DSM keeps them as they are.", state.Group.ValueString()))
}

func (r *groupMembersResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("group"), path.Root("group"), req, resp)
}

func setMembersState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, observed groupMembership, diags *diag.Diagnostics) {
	members, d := types.SetValueFrom(ctx, types.StringType, observed.members)
	diags.Append(d...)

	bound := map[string]attr.Value{}

	for _, m := range observed.members {
		if uid, ok := observed.uids[m]; ok {
			bound[m] = types.Int64Value(uid)
		}
	}

	uids, d := types.MapValue(types.Int64Type, bound)
	diags.Append(d...)

	diags.Append(state.Set(ctx, groupMembersResourceModel{
		ID:         types.StringValue(*observed.group.Name),
		Group:      types.StringValue(*observed.group.Name),
		Members:    members,
		GroupGID:   types.Int64Value(*observed.group.GID),
		MemberUIDs: uids,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, groupMembersIdentityModel{Group: types.StringValue(*observed.group.Name)})...)
	}
}

func quoteList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
	}

	return strings.Join(quoted, ", ")
}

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
	_ resource.ResourceWithModifyPlan  = (*groupMembersResource)(nil)
)

// The groups whose membership the provider guards.
const (
	everyoneGroup = "users"
	adminGroup    = "administrators"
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
			"`users`, which holds every user, is refused, and in `administrators` the members `admin` and the provider's own " +
			"account must stay and `guest` must not be added. Destroying the resource leaves the members in DSM as they are. " +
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
				Computed: true,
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

func (r *groupMembersResource) sessionUser() string {
	if r.data == nil || r.data.Client == nil {
		return ""
	}

	return r.data.Client.Username()
}

// membershipRefusal returns an error for a membership the provider never
// writes: anything on "users", or an administrators group without admin or
// the provider's own account, or with guest. Names compare
// case-insensitively, so the check errs towards refusing. While complete is
// false, members lacks names known only at apply, so a missing name is not
// refused yet.
func membershipRefusal(group string, members []string, complete bool, sessionUser string) diag.Diagnostics {
	var diags diag.Diagnostics

	has := func(name string) bool {
		return slices.ContainsFunc(members, func(m string) bool { return strings.EqualFold(m, name) })
	}

	switch {
	case strings.EqualFold(group, everyoneGroup):
		diags.AddAttributeError(path.Root("group"), "The users group is not managed",
			"DSM puts every local user in users, and its membership cannot change.")
	case strings.EqualFold(group, adminGroup):
		for _, keep := range []string{"admin", sessionUser} {
			if complete && keep != "" && !has(keep) {
				diags.AddAttributeError(path.Root("members"), "administrators must keep "+keep,
					fmt.Sprintf("Removing %q from administrators is refused: DSM relies on admin, and the provider's own account would lose "+
						"the rights every later run needs. Add it to members.", keep))
			}
		}

		if has("guest") {
			diags.AddAttributeError(path.Root("members"), "guest is never an administrator",
				"Adding the guest account to administrators would give anyone who can sign in as guest full control of DSM.")
		}
	}

	return diags
}

func (r *groupMembersResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan groupMembersResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Group.IsUnknown() || plan.Members.IsUnknown() {
		return
	}

	// A member can be known only at apply, such as a user created in the
	// same apply; the apply checks the whole set again.
	var members []string

	complete := true

	for _, e := range plan.Members.Elements() {
		if s, ok := e.(types.String); ok && !s.IsUnknown() && !s.IsNull() {
			members = append(members, s.ValueString())
		} else {
			complete = false
		}
	}

	resp.Diagnostics.Append(membershipRefusal(plan.Group.ValueString(), members, complete, r.sessionUser())...)
}

// current is a group and its members as DSM shows them, with the uid of
// every local user.
type current struct {
	group   dsmgroup.Group
	members []string
	uids    map[string]int64
}

// readMembers reads every local user's uid, finds the group by name, from
// the complete list, and reads its members.
func readMembers(ctx context.Context, c *client.Client, name string) (current, bool, error) {
	users, err := dsmuser.List(ctx, c)
	if err != nil {
		return current{}, false, err
	}

	uids := map[string]int64{}

	for _, u := range users {
		if u.Name != nil && u.UID != nil {
			uids[*u.Name] = *u.UID
		}
	}

	g, found, err := dsmgroup.Find(ctx, c, name)
	if err != nil || !found {
		return current{}, found, err
	}

	members, err := dsmgroup.Members(ctx, c, name)
	if err != nil {
		return current{}, false, err
	}

	slices.Sort(members)

	return current{group: g, members: members, uids: uids}, true, nil
}

// replacedMembers returns, sorted, the members state binds to a uid DSM now
// lists under another: users deleted and created again under the name. State
// without uids (import, or written before they existed) binds on the next
// read.
func replacedMembers(ctx context.Context, state groupMembersResourceModel, have current, diags *diag.Diagnostics) []string {
	if state.MemberUIDs.IsNull() || state.MemberUIDs.IsUnknown() {
		return nil
	}

	var bound map[string]int64
	diags.Append(state.MemberUIDs.ElementsAs(ctx, &bound, false)...)

	var out []string

	for name, uid := range bound {
		if now, ok := have.uids[name]; ok && now != uid {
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

	want, diags := setStrings(ctx, plan.Members)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	defer dsm.Serialize(c, "SYNO.Core.Group.Member:"+name)()

	have, found, err := readMembers(ctx, c, name)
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
	for _, m := range have.members {
		if !slices.Contains(want, m) {
			unlisted = append(unlisted, m)
		}
	}

	if len(unlisted) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("members"), "The group has members the configuration does not list",
			fmt.Sprintf("Group %q already has %s. Creating this resource would remove them unseen; add them to members, or import "+
				"the resource with an import block to see them in the plan.", name, quoteList(unlisted)))
		return
	}

	r.write(ctx, name, have, want, &resp.State, resp.Identity, &resp.Diagnostics, "Creating DSM group members")
}

func (r *groupMembersResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupMembersResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Group.ValueString()

	have, found, err := readMembers(ctx, r.data.Client, name)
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

	if !state.GroupGID.IsNull() && !state.GroupGID.IsUnknown() && *have.group.GID != state.GroupGID.ValueInt64() {
		resp.Diagnostics.AddWarning("Group was replaced outside Terraform",
			fmt.Sprintf("DSM's group %q has gid %d, but state has %d: it was deleted and created again. The membership of the old "+
				"group is forgotten, and the next plan manages the new group's members.", name, *have.group.GID, state.GroupGID.ValueInt64()))
		resp.State.RemoveResource(ctx)

		return
	}

	if gone := replacedMembers(ctx, state, have, &resp.Diagnostics); len(gone) > 0 {
		resp.Diagnostics.AddWarning("User was replaced outside Terraform",
			fmt.Sprintf("DSM lists the users %s under another uid: deleted and created again, and DSM took the old ones out of group %q. "+
				"The membership is forgotten, and the next plan shows creating it again for the new users.", strings.Join(gone, ", "), name))
		resp.State.RemoveResource(ctx)

		return
	}

	setMembersState(ctx, &resp.State, resp.Identity, have, &resp.Diagnostics)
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

	want, diags := setStrings(ctx, plan.Members)
	resp.Diagnostics.Append(diags...)

	prior, diags := setStrings(ctx, state.Members)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	defer dsm.Serialize(c, "SYNO.Core.Group.Member:"+name)()

	have, found, err := readMembers(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group members before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Group was deleted outside Terraform", fmt.Sprintf("DSM has no group named %q any more.", name))
		return
	}

	if *have.group.GID != state.GroupGID.ValueInt64() {
		resp.Diagnostics.AddError("Group was replaced outside Terraform", kit.ReplacedDetail("group", name, "gid",
			strconv.FormatInt(*have.group.GID, 10), strconv.FormatInt(state.GroupGID.ValueInt64(), 10)))
		return
	}

	if gone := replacedMembers(ctx, state, have, &resp.Diagnostics); len(gone) > 0 {
		resp.Diagnostics.AddError("User was replaced outside Terraform",
			fmt.Sprintf("DSM lists the users %s under another uid: deleted and created again outside Terraform after the plan was made, "+
				"and DSM took the old ones out of group %q. The provider will not add the new users in a plan made for the old ones. Run "+
				"terraform plan again: the refresh forgets the membership, and the plan shows creating it again.", strings.Join(gone, ", "), name))
		return
	}

	slices.Sort(prior)
	if !slices.Equal(have.members, prior) {
		resp.Diagnostics.AddError("Members changed after the plan",
			fmt.Sprintf("The members of group %q in DSM differ from the ones this plan was made against, so applying it would overwrite "+
				"a change nobody reviewed. Run terraform plan again.", name))
		return
	}

	r.write(ctx, name, have, want, &resp.State, resp.Identity, &resp.Diagnostics, "Updating DSM group members")
}

// write makes the group's members want: it checks every name against DSM's
// users and the guarded memberships, sends one change with the difference,
// and reads DSM back. State takes the last read, also after a failed write.
func (r *groupMembersResource) write(ctx context.Context, name string, have current, want []string, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics, summary string) {
	c := r.data.Client

	// Checked again at apply time, against the account the client signs in
	// with.
	if refusal := membershipRefusal(name, want, true, r.sessionUser()); refusal.HasError() {
		diags.Append(refusal...)
		return
	}

	var unknown []string
	for _, m := range want {
		if _, ok := have.uids[m]; !ok {
			unknown = append(unknown, m)
		}
	}

	if len(unknown) > 0 {
		diags.AddAttributeError(path.Root("members"), "No such user",
			fmt.Sprintf("DSM has no local user named exactly %s. DSM ignores unknown names, so the provider refuses them.", quoteList(unknown)))
		setMembersState(ctx, state, identity, have, diags)

		return
	}

	var add, remove []string
	for _, m := range want {
		if !slices.Contains(have.members, m) {
			add = append(add, m)
		}
	}

	for _, m := range have.members {
		if !slices.Contains(want, m) {
			remove = append(remove, m)
		}
	}

	if len(add) == 0 && len(remove) == 0 {
		setMembersState(ctx, state, identity, have, diags)
		return
	}

	last := have
	sorted := slices.Sorted(slices.Values(want))

	kit.Settle(ctx, diags, kit.Write{
		Summary: summary,
		Err:     dsmgroup.ChangeMembers(ctx, c, name, add, remove),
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

	setMembersState(ctx, state, identity, last, diags)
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

func setMembersState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, have current, diags *diag.Diagnostics) {
	members, d := types.SetValueFrom(ctx, types.StringType, have.members)
	diags.Append(d...)

	bound := map[string]attr.Value{}

	for _, m := range have.members {
		if uid, ok := have.uids[m]; ok {
			bound[m] = types.Int64Value(uid)
		}
	}

	uids, d := types.MapValue(types.Int64Type, bound)
	diags.Append(d...)

	diags.Append(state.Set(ctx, groupMembersResourceModel{
		ID:         types.StringValue(*have.group.Name),
		Group:      types.StringValue(*have.group.Name),
		Members:    members,
		GroupGID:   types.Int64Value(*have.group.GID),
		MemberUIDs: uids,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, groupMembersIdentityModel{Group: types.StringValue(*have.group.Name)})...)
	}
}

// setStrings reads a known set of strings.
func setStrings(ctx context.Context, s types.Set) ([]string, diag.Diagnostics) {
	var out []string
	diags := s.ElementsAs(ctx, &out, false)

	return out, diags
}

func quoteList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
	}

	return strings.Join(quoted, ", ")
}

package acl

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmacl "github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show an ACL.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*aclResource)(nil)
	_ resource.ResourceWithImportState    = (*aclResource)(nil)
	_ resource.ResourceWithIdentity       = (*aclResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*aclResource)(nil)
	_ resource.ResourceWithValidateConfig = (*aclResource)(nil)
)

// NewACLResource returns the synology_acl resource.
func NewACLResource() resource.Resource {
	return &aclResource{}
}

type aclResource struct {
	data *kit.ProviderData
}

type aclModel struct {
	ID            types.String `tfsdk:"id"`
	Path          types.String `tfsdk:"path"`
	ShareUUID     types.String `tfsdk:"share_uuid"`
	RealPath      types.String `tfsdk:"real_path"`
	InheritParent types.Bool   `tfsdk:"inherit_parent"`
	Entries       []entryModel `tfsdk:"entries"`
}

type aclIdentityModel struct {
	Path types.String `tfsdk:"path"`
}

func (r *aclResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_acl"
}

func stringSet(values ...string) types.Set {
	elems := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elems = append(elems, types.StringValue(v))
	}

	return types.SetValueMust(types.StringType, elems)
}

func (r *aclResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The explicit Windows ACL entries of one folder or file inside a shared folder (File Station > Properties > " +
			"Permission), and whether it inherits its parent's. It is authoritative for the explicit entries: DSM's become exactly " +
			"these, in any order; inherited entries are not managed. A shared folder's own root is refused: its permissions are " +
			"`synology_share_permissions`. Creating refuses a path that already has other explicit entries, or whose inheritance " +
			"differs from `inherit_parent` (import it instead), and an entry that would deny the account the provider signs in with. " +
			"Descendants are not rewritten. Destroying forgets the ACL and leaves DSM as it is, because removing the entries could " +
			"leave a folder nobody can open.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The path.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"path": schema.StringAttribute{
				Description: "Folder or file, as a path that starts with its shared folder, such as `/media/films`. Changing it " +
					"forgets the ACL on the old path and writes it to the new one.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"share_uuid": schema.StringAttribute{
				Description:   "UUID of the shared folder the path lies in. When the folder is recreated, the ACL leaves state with a warning.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"real_path": schema.StringAttribute{
				Description:   "The path on the volume, such as `/volume1/media/films`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"inherit_parent": schema.BoolAttribute{
				Description: "Inherit the parent folder's entries in addition to the explicit ones. Defaults to true, as DSM creates folders.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"entries": schema.ListNestedAttribute{
				Description: "Explicit entries. An empty list leaves only what the path inherits. DSM keeps at most 200.",
				Required:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"principal_type": schema.StringAttribute{
						Description: "`user`, `group`, `owner` (the file's owner) or `everyone`.",
						Required:    true,
					},
					"principal": schema.StringAttribute{
						Description: "Local user or group name; required for `user` and `group`, and left out for `owner` and `everyone`.",
						Optional:    true,
					},
					"type": schema.StringAttribute{Description: "`allow` or `deny`.", Required: true},
					"permissions": schema.SetAttribute{
						Description: "Permissions, by DSM's names: " + strings.Join(dsmacl.Permissions, ", ") + ".",
						ElementType: types.StringType,
						Required:    true,
					},
					"applies_to": schema.SetAttribute{
						Description: "Where the entry applies: `this_folder`, `child_folders`, `child_files`. Defaults to all three.",
						ElementType: types.StringType,
						Optional:    true,
						Computed:    true,
						Default:     setdefault.StaticValue(stringSet(appliesTo...)),
					},
					"no_propagate": schema.BoolAttribute{
						Description: "Apply to the direct children only, not to everything below. Defaults to false.",
						Optional:    true,
						Computed:    true,
						Default:     booldefault.StaticBool(false),
					},
				}},
			},
		},
	}
}

func (r *aclResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"path": identityschema.StringAttribute{Description: "Folder or file path, starting with its shared folder.", RequiredForImport: true},
		},
	}
}

func (r *aclResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// known reports a value that is neither null nor unknown.
func known(v interface {
	IsNull() bool
	IsUnknown() bool
},
) bool {
	return !v.IsNull() && !v.IsUnknown()
}

// pathProblem returns why p cannot be managed, or "".
func pathProblem(p string) string {
	if why := client.CheckNASPath(p); why != "" {
		return why
	}

	if len(client.NASPathSegments(p)) < 2 {
		return "names a shared folder's root, whose permissions are synology_share_permissions; name a folder or file inside it"
	}

	return ""
}

func (r *aclResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	// The entries are read as a list value: the list, an entry or a value
	// in it may be unknown until apply, and each rule is skipped while its
	// input is.
	var nasPath types.String

	var entries types.List

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("path"), &nasPath)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("entries"), &entries)...)

	if resp.Diagnostics.HasError() {
		return
	}

	if v := nasPath; !v.IsNull() && !v.IsUnknown() {
		if why := pathProblem(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
		}
	}

	if !known(entries) {
		return
	}

	if len(entries.Elements()) > 200 {
		resp.Diagnostics.AddAttributeError(path.Root("entries"), "Too many entries", "DSM keeps at most 200 explicit entries.")
	}

	for i, element := range entries.Elements() {
		at := path.Root("entries").AtListIndex(i)

		object, ok := element.(types.Object)
		if !ok || !known(object) {
			continue
		}

		var e entryModel
		if d := object.As(ctx, &e, basetypes.ObjectAsOptions{}); d.HasError() {
			resp.Diagnostics.Append(d...)
			continue
		}

		if v := e.PrincipalType; !v.IsUnknown() && !v.IsNull() {
			switch t := v.ValueString(); {
			case !slices.Contains(principalTypes, t):
				resp.Diagnostics.AddAttributeError(at.AtName("principal_type"), "Invalid principal type", "Set principal_type to user, group, owner or everyone.")
			case (t == dsmacl.OwnerUser || t == dsmacl.OwnerGroup) && e.Principal.IsNull():
				resp.Diagnostics.AddAttributeError(at.AtName("principal"), "Missing principal", "A user or group entry names its user or group.")
			case (t == dsmacl.OwnerOwner || t == dsmacl.OwnerEveryone) && !e.Principal.IsNull():
				resp.Diagnostics.AddAttributeError(at.AtName("principal"), "Unexpected principal", "An owner or everyone entry names no principal.")
			}
		}

		if v := e.Type; !v.IsUnknown() && !v.IsNull() && v.ValueString() != "allow" && v.ValueString() != "deny" {
			resp.Diagnostics.AddAttributeError(at.AtName("type"), "Invalid type", "Set type to allow or deny.")
		}

		for _, s := range []struct {
			name    string
			set     types.Set
			allowed []string
		}{{"permissions", e.Permissions, dsmacl.Permissions}, {"applies_to", e.AppliesTo, appliesTo}} {
			if !known(s.set) {
				continue
			}

			if len(s.set.Elements()) == 0 {
				resp.Diagnostics.AddAttributeError(at.AtName(s.name), "Empty "+s.name, "Name at least one.")
			}

			for _, element := range s.set.Elements() {
				v, ok := element.(types.String)
				if !ok || !known(v) {
					continue
				}

				if !slices.Contains(s.allowed, v.ValueString()) {
					resp.Diagnostics.AddAttributeError(at.AtName(s.name), "Invalid "+s.name,
						fmt.Sprintf("%q is not one of %s.", v.ValueString(), strings.Join(s.allowed, ", ")))
				}
			}
		}
	}
}

// target is the path a resource manages, resolved against its shared folder.
type target struct {
	nas, real, share, uuid string
}

// resolve finds the path's shared folder. found is false when DSM does not
// list it.
func (r *aclResource) resolve(ctx context.Context, nasPath string) (target, bool, error) {
	share := client.NASPathSegments(nasPath)[0]

	sh, found, err := dsmshare.Find(ctx, r.data.Client, share)
	if err != nil || !found {
		return target{}, false, err
	}

	if sh.Volume == nil {
		return target{}, false, &client.UnexpectedReplyError{API: dsmshare.MethodList.API, Method: dsmshare.MethodList.Name, What: "DSM lists the shared folder without its volume"}
	}

	return target{nas: nasPath, real: *sh.Volume + nasPath, share: share, uuid: *sh.UUID}, true, nil
}

func desiredEntries(ctx context.Context, entries []entryModel, diags *diag.Diagnostics) []dsmacl.Entry {
	out := make([]dsmacl.Entry, 0, len(entries))
	for _, e := range entries {
		out = append(out, toEntry(ctx, e, diags))
	}

	return out
}

func (r *aclResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan aclModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	desired := desiredEntries(ctx, plan.Entries, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	t, found, err := r.resolve(ctx, plan.Path.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "No such shared folder",
			fmt.Sprintf("DSM lists no shared folder %q for path %q.", client.NASPathSegments(plan.Path.ValueString())[0], plan.Path.ValueString()))
		return
	}

	current, ok := r.read(ctx, t, &resp.Diagnostics)
	if !ok {
		return
	}

	// Never adopt: explicit entries a new resource would replace, and an
	// inheritance it would switch, cannot show in its plan. Entries that are
	// already exactly the configured ones change nothing, and destroying
	// only forgets them, so a replacement (after a taint, or -replace) finds
	// the entries the resource wrote and goes on.
	if explicit := current.Explicit(); len(explicit) > 0 && !sameSet(explicit, desired) {
		resp.Diagnostics.AddError("Path already has explicit ACL entries",
			fmt.Sprintf("%q already has %d explicit ACL entries, which this resource would replace without the plan showing them. "+
				"Import the ACL with an import block to review them as a diff.", t.nas, len(explicit)))
		return
	}

	if inherit := plan.InheritParent.ValueBool(); current.Inherited != inherit {
		resp.Diagnostics.AddAttributeError(path.Root("inherit_parent"), "Path inherits differently",
			fmt.Sprintf("%q has inheritance %s in DSM, and this resource would switch it %s with inherit_parent = %t without the plan "+
				"showing the change. Set inherit_parent = %t, or import the ACL with an import block to review the change as a diff.",
				t.nas, onOff(current.Inherited), onOff(inherit), inherit, current.Inherited))
		return
	}

	r.write(ctx, t, current, desired, plan, &resp.State, resp.Identity, &resp.Diagnostics)
}

func onOff(b bool) string {
	if b {
		return "on"
	}

	return "off"
}

// ModifyPlan keeps state's entries when the configured ones are the same set
// in another order: DSM may list explicit entries in another order than they
// were configured, such as after an import, and the order does not change
// what they grant.
func (r *aclResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var planned, prior types.List
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("entries"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("entries"), &prior)...)

	if resp.Diagnostics.HasError() || planned.IsNull() || prior.IsNull() || planned.Equal(prior) {
		return
	}

	if v, err := planned.ToTerraformValue(ctx); err != nil || !v.IsFullyKnown() {
		return
	}

	var want, have []entryModel
	resp.Diagnostics.Append(planned.ElementsAs(ctx, &want, false)...)
	resp.Diagnostics.Append(prior.ElementsAs(ctx, &have, false)...)

	if resp.Diagnostics.HasError() {
		return
	}

	// Terraform accepts a planned value that differs from the configuration
	// only when it is exactly the prior one.
	if sameSet(desiredEntries(ctx, want, &resp.Diagnostics), desiredEntries(ctx, have, &resp.Diagnostics)) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("entries"), prior)...)
	}
}

// read reads the ACL of a resolved path, explaining a missing path and
// entries the provider cannot write back.
func (r *aclResource) read(ctx context.Context, t target, diags *diag.Diagnostics) (dsmacl.ACL, bool) {
	current, err := dsmacl.Get(ctx, r.data.Client, t.real)

	switch {
	case client.ErrorCode(err) == dsmacl.CodeBadPath || client.ErrorCode(err) == dsmacl.CodeNoPath:
		diags.AddAttributeError(path.Root("path"), "No such path", fmt.Sprintf("DSM has no folder or file %q.", t.nas))
		return current, false
	case err != nil:
		kit.AddError(diags, "Reading DSM ACL", err)
		return current, false
	case !current.Editable:
		diags.AddError("ACL cannot be changed", fmt.Sprintf("DSM reports the ACL of %q as not editable.", t.nas))
		return current, false
	}

	if e := unrecognised(current.Explicit()); e != nil {
		diags.AddError("ACL names an unrecognised principal",
			fmt.Sprintf("%q has an explicit entry for %s, such as a user or group that was deleted. The provider cannot write it back; "+
				"remove it in File Station first.", t.nas, describe(*e)))
		return current, false
	}

	return current, true
}

func (r *aclResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state aclModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	nasPath := state.Path.ValueString()
	seen := !state.ShareUUID.IsNull() && !state.ShareUUID.IsUnknown()

	remove := func() {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, aclIdentityModel{Path: state.Path})...)
		}

		resp.State.RemoveResource(ctx)
	}

	if why := pathProblem(nasPath); why != "" {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
		return
	}

	t, found, err := r.resolve(ctx, nasPath)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	case !found && seen:
		resp.Diagnostics.AddWarning("Shared folder is unavailable",
			fmt.Sprintf("DSM does not list the shared folder of %q, so its ACL cannot be read. It stays in state unchanged.", nasPath))
		return
	case !found:
		remove()
		return
	case seen && t.uuid != state.ShareUUID.ValueString():
		resp.Diagnostics.AddWarning("Shared folder was recreated",
			fmt.Sprintf("The shared folder of %q has a new UUID, so the ACL in state belonged to the folder it replaced.", nasPath))
		remove()

		return
	}

	current, err := dsmacl.Get(ctx, r.data.Client, t.real)

	switch {
	case client.ErrorCode(err) == dsmacl.CodeBadPath || client.ErrorCode(err) == dsmacl.CodeNoPath:
		remove()
		return
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM ACL", err)
		return
	}

	setState(ctx, &resp.State, resp.Identity, t, current, state.Entries, &resp.Diagnostics)
}

func (r *aclResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state aclModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	desired := desiredEntries(ctx, plan.Entries, &resp.Diagnostics)
	prior := desiredEntries(ctx, state.Entries, &resp.Diagnostics)

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	t, found, err := r.resolve(ctx, state.Path.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found || t.uuid != state.ShareUUID.ValueString() {
		resp.Diagnostics.AddError("Shared folder is gone or was replaced",
			fmt.Sprintf("DSM no longer lists the shared folder of %q with the UUID in state. Refresh to see what Terraform plans next.", t.nas))
		return
	}

	current, ok := r.read(ctx, t, &resp.Diagnostics)
	if !ok {
		return
	}

	if !sameSet(current.Explicit(), prior) || current.Inherited != state.InheritParent.ValueBool() {
		resp.Diagnostics.AddError("ACL changed after the plan",
			fmt.Sprintf("The ACL of %q differs from what the plan was made against. Run terraform plan again and review the changes.", t.nas))
		return
	}

	r.write(ctx, t, current, desired, plan, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *aclResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("ACL forgotten, not reset",
		"Terraform no longer manages this ACL. DSM keeps its entries exactly as they are.")
}

func (r *aclResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "" {
		if why := pathProblem(req.ID); why != "" {
			resp.Diagnostics.AddError("Invalid import ID", "The import ID is the path, starting with its shared folder; it "+why+".")
			return
		}
	}

	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("path"), path.Root("path"), req, resp)
}

// write checks the change would not lock the provider's own account out,
// writes it unless DSM already shows it, reads DSM back, and puts what DSM
// shows into state.
func (r *aclResource) write(ctx context.Context, t target, current dsmacl.ACL, desired []dsmacl.Entry, plan aclModel,
	state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics,
) {
	c, inherit := r.data.Client, plan.InheritParent.ValueBool()

	if sameSet(current.Explicit(), desired) && current.Inherited == inherit {
		setState(ctx, state, identity, t, current, plan.Entries, diags)
		return
	}

	change := dsmacl.Change{RealPath: t.real, NASPath: t.nas, Entries: desired, Inherit: inherit}

	denied, err := dsmacl.SelfDenied(ctx, c, change)
	if err != nil {
		kit.AddError(diags, "Checking the ACL against the provider's account", err)
		return
	}

	if denied {
		diags.AddAttributeError(path.Root("entries"), "ACL would deny the provider's account",
			fmt.Sprintf("DSM reports that these entries would deny the account the provider signs in with access to %q. The provider "+
				"does not lock itself out; change the entries.", t.nas))
		return
	}

	observed, have := current, true
	budget := r.data.Budget(readBackBudget)

	// DSM applies the ACL as a background task; once it finished, the task
	// is ended, as DSM's dialog does.
	taskID, err := dsmacl.Set(ctx, c, change)
	if err == nil && taskID != "" {
		finished, taskErr := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
			return dsmacl.TaskFinished(ctx, c, taskID)
		})

		switch {
		case taskErr != nil && !client.Transient(taskErr):
			// The task failed, such as for a principal DSM does not have:
			// the write failed.
			err = taskErr
			_ = dsmacl.StopTask(ctx, c, taskID)
		case taskErr != nil:
			kit.AddWarning(diags, "Reading DSM ACL task", taskErr)
		case !finished:
			diags.AddWarning("DSM ACL task still running",
				fmt.Sprintf("DSM had not finished applying the ACL of %q when the provider read it back.", t.nas))
		default:
			if stopErr := dsmacl.StopTask(ctx, c, taskID); stopErr != nil {
				kit.AddWarning(diags, "Ending DSM ACL task", stopErr)
			}
		}
	}

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Writing DSM ACL",
		Err:     err,
		Budget:  budget,
		Done: func(ctx context.Context) (bool, error) {
			got, err := dsmacl.Get(ctx, c, t.real)
			if err != nil {
				return false, err
			}

			observed, have = got, true

			return sameSet(got.Explicit(), desired) && got.Inherited == inherit, nil
		},
		NotStored: fmt.Sprintf("DSM accepted the ACL of %q, but shows different entries.", t.nas),
	})

	if have {
		setState(ctx, state, identity, t, observed, plan.Entries, diags)
	}
}

// setState writes what DSM shows. When DSM's explicit entries are the
// configured ones in another order, state keeps the configured order, so
// the plan stays empty.
func setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, t target, got dsmacl.ACL, ordered []entryModel, diags *diag.Diagnostics) {
	explicit := got.Explicit()

	entries := make([]entryModel, 0, len(explicit))
	if sameSet(explicit, desiredEntries(ctx, ordered, diags)) {
		for _, e := range ordered {
			entries = append(entries, fromEntry(toEntry(ctx, e, diags)))
		}
	} else {
		for _, e := range explicit {
			entries = append(entries, fromEntry(e))
		}
	}

	diags.Append(state.Set(ctx, aclModel{
		ID:            types.StringValue(t.nas),
		Path:          types.StringValue(t.nas),
		ShareUUID:     types.StringValue(t.uuid),
		RealPath:      types.StringValue(t.real),
		InheritParent: types.BoolValue(got.Inherited),
		Entries:       entries,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, aclIdentityModel{Path: types.StringValue(t.nas)})...)
	}
}

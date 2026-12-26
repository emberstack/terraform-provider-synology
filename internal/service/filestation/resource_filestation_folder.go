package filestation

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*fileStationFolderResource)(nil)
	_ resource.ResourceWithImportState    = (*fileStationFolderResource)(nil)
	_ resource.ResourceWithIdentity       = (*fileStationFolderResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*fileStationFolderResource)(nil)
	_ resource.ResourceWithValidateConfig = (*fileStationFolderResource)(nil)
)

// NewFileStationFolderResource returns the synology_filestation_folder resource.
func NewFileStationFolderResource() resource.Resource {
	return &fileStationFolderResource{}
}

type fileStationFolderResource struct {
	data *kit.ProviderData
}

type fileStationFolderResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	Path               types.String `tfsdk:"path"`
	CreateParents      types.Bool   `tfsdk:"create_parents"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
	ForceDestroy       types.Bool   `tfsdk:"force_destroy"`
	RealPath           types.String `tfsdk:"real_path"`
	CreatedTime        types.String `tfsdk:"created_time"`
}

func (r *fileStationFolderResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_filestation_folder"
	// A move changes the path, which is the identity.
	resp.ResourceBehavior.MutableIdentity = true
}

func (r *fileStationFolderResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A folder inside a shared folder (File Station). Creating refuses a folder that already exists (import it " +
			"instead). Changing `path` renames or moves the folder in place, with its contents, also into another shared folder. " +
			"Deleting removes an empty folder only, unless `force_destroy` is true: the provider checks first, and DSM refuses one " +
			"with contents too. `deletion_protection`, true by default, has to be turned off before either. A folder deleted outside " +
			"Terraform is created again, empty; while its shared folder is unavailable, it stays in state unchanged and cannot be deleted. " +
			moveLimits("folder", "empty"),
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The folder's path.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"path": schema.StringAttribute{
				Description: "Path of the folder, starting with its shared folder, such as `/docker/app`. Changing it renames or moves " +
					"the folder with everything in it; the destination's parent folder must exist and the new path must be free. Folders " +
					"and files managed inside it should refer to this attribute, so that they follow the move. A folder that holds a mount " +
					"point is not moved. " + moveNote("folder"),
				Required: true,
			},
			"create_parents": schema.BoolAttribute{
				Description: "Create missing parent folders when creating this one. Folders created that way are not managed by Terraform. " +
					"DSM then reports no error for a folder that already exists, so a folder that appears between the provider's existence check " +
					"and its create is taken as created. Defaults to false.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to delete the folder. Defaults to true.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"force_destroy": schema.BoolAttribute{
				Description: "When true and `deletion_protection` is false, destroying deletes the folder and everything in it, " +
					"including files Terraform does not manage; the destroy plan warns when the folder has contents. With the shared " +
					"folder's recycle bin on, DSM moves the contents to `#recycle`. A folder that holds a mount point is never deleted " +
					"recursively. Changing it changes state only. Defaults to false.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"real_path": schema.StringAttribute{
				Description:   "The folder's path on its volume, such as `/volume1/docker/app`, for bind mounts.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_time": schema.StringAttribute{
				Description: "When DSM created the folder, in RFC 3339 UTC. A rename or move keeps it (a move to another shared folder plans it as " +
					"known after the move, since DSM copies between volumes, as does a move of a folder that has none); the provider uses it to recognise " +
					"the folder at its new path when a parent folder's move took it there. While an image is mounted on the folder, " +
					"DSM shows the image's times instead: the folder keeps the time it had, and a folder first read while mounted " +
					"(as by an import) has none until the image is unmounted. An update returns the `created_time` and `real_path` it " +
					"planned, so a plan made with `-refresh=false` after a change in DSM still applies, and the next refresh shows the change.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *fileStationFolderResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"path": identityschema.StringAttribute{
				Description:       "Path of the folder.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *fileStationFolderResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *fileStationFolderResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileStationFolderResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkPath(config.Path, &resp.Diagnostics)
}

func (r *fileStationFolderResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}

	var state fileStationFolderResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.Plan.Raw.IsNull() {
		switch {
		case folderProtected(state):
			resp.Diagnostics.AddError("Deletion protection is on", folderProtectionDetail(state.Path.ValueString()))
		case state.ForceDestroy.ValueBool() && r.data != nil:
			// Advisory: the count may change before the apply.
			if n, err := dsmfilestation.Count(ctx, r.data.Client, state.Path.ValueString()); err == nil && n > 0 {
				resp.Diagnostics.AddWarning("Destroying deletes the folder's contents",
					fmt.Sprintf("force_destroy is true, so destroying %q deletes it and the %d entries in it, with everything below them, "+
						"including files Terraform does not manage. With the shared folder's recycle bin on, DSM moves them to #recycle.",
						state.Path.ValueString(), n))
			}
		}

		return
	}

	var plan fileStationFolderResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	movePlan(state.Path, plan.Path, &plan.ID, &plan.RealPath, &plan.CreatedTime, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

func (r *fileStationFolderResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationFolderResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	p := plan.Path.ValueString()

	existing, found, err := dsmfilestation.Stat(ctx, c, p)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM before creating the folder", err)
		return
	}

	if found {
		resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Path already exists", existsDetail(p, existing.IsDir))
		return
	}

	if err := dsmfilestation.CreateFolder(ctx, c, p, plan.CreateParents.ValueBool()); err != nil {
		inner := client.InnerCodes(err)

		switch {
		case client.ErrorCode(err) == dsmfilestation.CodeCreateFailed && slices.Contains(inner, dsmfilestation.CodeExists):
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Path already exists",
				fmt.Sprintf("Something appeared at %q while the folder was being created. The provider never adopts an existing folder; import it with an import block instead.", p))
			return
		case client.ErrorCode(err) == dsmfilestation.CodeCreateFailed && slices.Contains(inner, dsmfilestation.CodeNotFound):
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Parent folder is missing", parentMissingDetail(p))
			return
		case !client.OutcomeUnknown(err):
			kit.AddError(&resp.Diagnostics, "Creating DSM folder", err)
			return
		}

		// The outcome is unknown: read instead of sending the create again.
		if e, found, readErr := dsmfilestation.Stat(ctx, c, p); readErr == nil && found && e.IsDir {
			setFolderState(ctx, &resp.State, resp.Identity, plan, e, &resp.Diagnostics)
			kit.LostReply(&resp.Diagnostics, "folder", p, plan.DeletionProtection.ValueBool())
		}

		kit.AddError(&resp.Diagnostics, "Creating DSM folder", err)

		return
	}

	var created dsmfilestation.Entry
	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		e, found, err := dsmfilestation.Stat(ctx, c, p)
		created = e
		return found, err
	})

	switch {
	case err != nil:
		kit.CreatedUnread(&resp.Diagnostics, "folder", p, err)
		return
	case !converged:
		resp.Diagnostics.AddError("DSM accepted the create, but the folder did not appear", fmt.Sprintf("No folder appeared at %q.", p))
		return
	case !created.IsDir:
		resp.Diagnostics.AddError("DSM created something other than a folder", fmt.Sprintf("%q is a file, not a folder. Check it in DSM.", p))
		return
	}

	setFolderState(ctx, &resp.State, resp.Identity, plan, created, &resp.Diagnostics)
}

func (r *fileStationFolderResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fileStationFolderResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	e, found, err := dsmfilestation.Stat(ctx, r.data.Client, state.Path.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM folder", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, pathIdentityModel{Path: state.Path})...)
		}

		// A folder seen before (it has a real path; an import has none)
		// stays while its shared folder is unavailable. Otherwise it leaves
		// state: creating an empty folder in its place loses nothing.
		seen := kit.Known(state.RealPath)
		if holdOrForget(ctx, r.data.Client, state.Path.ValueString(), seen, &resp.Diagnostics) {
			return
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if !e.IsDir {
		resp.Diagnostics.AddError("A file is where the folder was", fmt.Sprintf("%q is a file on DSM, not a folder. Remove it in DSM, or remove this resource from Terraform.", e.Path))
		return
	}

	// Import leaves the Terraform-only attributes null.
	if !kit.Known(state.DeletionProtection) {
		state.DeletionProtection = types.BoolValue(true)
	}

	if !kit.Known(state.CreateParents) {
		state.CreateParents = types.BoolValue(false)
	}

	if !kit.Known(state.ForceDestroy) {
		state.ForceDestroy = types.BoolValue(false)
	}

	setFolderState(ctx, &resp.State, resp.Identity, state, e, &resp.Diagnostics)
}

func (r *fileStationFolderResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state fileStationFolderResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client

	if !plan.Path.Equal(state.Path) {
		_, leaf := dsmfilestation.Split(state.Path.ValueString())

		res := move{
			data: r.data, oldPath: state.Path.ValueString(), newPath: plan.Path.ValueString(), isDir: true,
			same: sameCrtime(c, state.CreatedTime, leaf),
		}.relocate(ctx, &resp.Diagnostics)

		switch res.outcome {
		case moveDone:
			setUpdatedFolderState(ctx, &resp.State, resp.Identity, plan, res.entry, &resp.Diagnostics)
		case moveFollowed:
			setFolderState(ctx, &resp.State, resp.Identity, state, res.entry, &resp.Diagnostics)
		case moveNone:
		}

		return
	}

	// Only Terraform-side attributes changed; DSM has nothing to store.
	e, found, err := dsmfilestation.Stat(ctx, c, state.Path.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM folder before update", err)
		return
	}

	if !found && refuseUnlessShareThere(ctx, c, state.Path.ValueString(), "updated", &resp.Diagnostics) {
		return
	}

	if !found || !e.IsDir {
		resp.Diagnostics.AddError("Folder is missing on DSM", fmt.Sprintf("DSM has no folder at %q. Refresh to see what Terraform plans next.", state.Path.ValueString()))
		return
	}

	setUpdatedFolderState(ctx, &resp.State, resp.Identity, plan, e, &resp.Diagnostics)
}

func (r *fileStationFolderResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fileStationFolderResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	p := state.Path.ValueString()

	if folderProtected(state) {
		resp.Diagnostics.AddError("Deletion protection is on", folderProtectionDetail(p))
		return
	}

	e, found, err := dsmfilestation.Stat(ctx, c, p)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM folder before delete", err)
		return
	}

	if !found {
		refuseWhileUnavailable(ctx, c, p, &resp.Diagnostics)
		return
	}

	if !e.IsDir {
		resp.Diagnostics.AddError("A file is where the folder was", fmt.Sprintf("%q is a file on DSM, not a folder, so it is not deleted.", p))
		return
	}

	// A mount point shows the image's times, not the folder's, so its time
	// says nothing; the image's content makes it not empty below.
	mounted := e.MountPointType != nil && *e.MountPointType != ""
	if !mounted && !refuseAnotherObject(e, state.CreatedTime, "folder", &resp.Diagnostics) {
		return
	}

	n, err := dsmfilestation.Count(ctx, c, p)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Listing DSM folder before delete", err)
		return
	}

	if n > 0 && !state.ForceDestroy.ValueBool() {
		resp.Diagnostics.AddError("Folder is not empty", notEmptyDetail(p, n, mounted))
		return
	}

	if n > 0 {
		r.deleteRecursive(ctx, e, &resp.Diagnostics)
		return
	}

	writeErr := dsmfilestation.Delete(ctx, c, p)
	if client.ErrorCode(writeErr) == dsmfilestation.CodeDeleteFailed {
		// Something arrived after the listing, or the folder is the mount
		// point of an empty image; DSM kept it.
		resp.Diagnostics.AddError("Folder is not empty", notEmptyDetail(p, -1, mounted))
		return
	}

	// DSM reports success for a missing path too, so only a read decides.
	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM folder",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmfilestation.Stat(ctx, c, p)
			return !found, err
		},
		NotStored: fmt.Sprintf("Folder %q is still there.", p),
	})
}

// deleteRecursive deletes the folder e and everything in it, refusing one
// that holds a mount point: DSM deletes what lies beside the mount, then fails.
func (r *fileStationFolderResource) deleteRecursive(ctx context.Context, e dsmfilestation.Entry, diags *diag.Diagnostics) {
	c := r.data.Client
	p := e.Path

	if !refuseMountInside(ctx, c, e, "deleted recursively", diags) {
		return
	}

	writeErr := dsmfilestation.DeleteRecursive(ctx, c, p, taskBudget)

	if errors.As(writeErr, new(*dsmfilestation.TaskFailedError)) {
		kit.AddError(diags, "Deleting DSM folder", writeErr)
		diags.AddError("The folder was partly deleted", fmt.Sprintf("DSM could not delete everything in %q. It stays in state; "+
			"the next destroy deletes what is left.", p))

		return
	}

	// kit.Settle would read back once after a task DSM dropped or one that
	// outran the wait, which it takes for a refusal; DSM may still be deleting.
	gone, readErr := kit.Converge(ctx, budgetFor(writeErr, r.data.Budget(readBackBudget)), func(ctx context.Context) (bool, error) {
		_, found, err := dsmfilestation.Stat(ctx, c, p)
		return !found, err
	})

	switch {
	case readErr != nil:
		if writeErr != nil {
			kit.AddError(diags, "Deleting DSM folder", writeErr)
		}

		kit.AddError(diags, "Reading DSM after the change", readErr)
	case gone && writeErr != nil:
		kit.AddWarning(diags, "DSM reported an error, but the change took effect", writeErr)
	case gone:
	case writeErr != nil:
		kit.AddError(diags, "Deleting DSM folder", writeErr)
	default:
		diags.AddError("DSM accepted the change, but did not show it", fmt.Sprintf("Folder %q is still there.", p))
	}
}

func (r *fileStationFolderResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importPath(ctx, req, resp)
}

func folderProtected(state fileStationFolderResourceModel) bool {
	return state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool()
}

func folderProtectionDetail(p string) string {
	return kit.ProtectionDetail("folder", p)
}

// notEmptyDetail explains why the folder p, which holds n entries (-1 when not
// counted), is not deleted; mounted is whether it is a mount point, whose
// entries are the mount's.
func notEmptyDetail(p string, n int, mounted bool) string {
	if mounted {
		return fmt.Sprintf("Folder %q is a mount point, and what it holds is the mount's. Unmount it first, for example by destroying its "+
			"synology_filestation_iso_mount, or remove it from Terraform with a removed block (lifecycle { destroy = false }) to leave it on DSM.", p)
	}

	what := "has contents"
	if n > 0 {
		what = fmt.Sprintf("holds %d entries", n)
	}

	return fmt.Sprintf("Folder %q %s, and the provider only deletes an empty folder. Delete its contents first, "+
		"or remove it from Terraform with a removed block (lifecycle { destroy = false }) to leave it on DSM.", p, what)
}

// setFolderState writes the observed folder to state and identity, with the
// attributes Terraform tracks itself taken from m.
func setFolderState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m fileStationFolderResourceModel, e dsmfilestation.Entry, diags *diag.Diagnostics) {
	writeFolderState(ctx, state, identity, observedFolder(m, e), diags)
}

// setUpdatedFolderState writes what an update leaves: the attributes DSM
// decides as planned (see plannedOrObserved), such as a creation time a mount
// made since the plan hides.
func setUpdatedFolderState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, plan fileStationFolderResourceModel, e dsmfilestation.Entry, diags *diag.Diagnostics) {
	m := observedFolder(plan, e)
	m.ID, m.RealPath, m.CreatedTime = plannedOrObserved(plan.ID, m.ID), plannedOrObserved(plan.RealPath, m.RealPath), plannedOrObserved(plan.CreatedTime, m.CreatedTime)

	writeFolderState(ctx, state, identity, m, diags)
}

func writeFolderState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m fileStationFolderResourceModel, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, pathIdentityModel{Path: m.Path})...)
	}
}

// observedFolder is the folder e as DSM shows it, with the attributes
// Terraform tracks itself taken from m.
func observedFolder(m fileStationFolderResourceModel, e dsmfilestation.Entry) fileStationFolderResourceModel {
	// While an image is mounted on the folder, DSM shows the times of the
	// image's root, not the folder's: the folder keeps the creation time it
	// had. One first read while mounted (as by an import), or one equal to
	// the image's (recorded while mounted by an earlier version of the
	// provider), is no time of the folder's own: it has none until a read
	// after the unmount.
	created := timeValue(e.CrTime)
	if e.MountPointType != nil && *e.MountPointType != "" {
		created = types.StringNull()
		if kit.Known(m.CreatedTime) && !m.CreatedTime.Equal(timeValue(e.CrTime)) {
			created = m.CreatedTime
		}
	}

	return fileStationFolderResourceModel{
		ID:                 types.StringValue(e.Path),
		Path:               types.StringValue(e.Path),
		CreateParents:      m.CreateParents,
		DeletionProtection: m.DeletionProtection,
		ForceDestroy:       m.ForceDestroy,
		RealPath:           types.StringValue(e.RealPath),
		CreatedTime:        created,
	}
}

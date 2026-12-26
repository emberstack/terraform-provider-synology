package filestation

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*fileStationISOMountResource)(nil)
	_ resource.ResourceWithImportState    = (*fileStationISOMountResource)(nil)
	_ resource.ResourceWithIdentity       = (*fileStationISOMountResource)(nil)
	_ resource.ResourceWithValidateConfig = (*fileStationISOMountResource)(nil)
)

// NewFileStationISOMountResource returns the synology_filestation_iso_mount
// resource.
func NewFileStationISOMountResource() resource.Resource {
	return &fileStationISOMountResource{}
}

type fileStationISOMountResource struct {
	data *kit.ProviderData
}

type fileStationISOMountResourceModel struct {
	ID         types.String `tfsdk:"id"`
	Source     types.String `tfsdk:"source"`
	MountPoint types.String `tfsdk:"mount_point"`
	AutoMount  types.Bool   `tfsdk:"auto_mount"`
	RealPath   types.String `tfsdk:"real_path"`
}

type mountIdentityModel struct {
	MountPoint types.String `tfsdk:"mount_point"`
}

func (r *fileStationISOMountResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_filestation_iso_mount"
}

func (r *fileStationISOMountResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An ISO image mounted on a folder (File Station > Tools > Mount ISO). The folder must exist and be empty, and " +
			"is managed elsewhere, such as by a `synology_filestation_folder`; the mount shows the image's files there, read-only. " +
			"Creating needs ISO mounts allowed in File Station, and refuses a folder that is already a mount point (import it instead). " +
			"Any change mounts again; destroying unmounts and leaves the folder and the image. A mount removed outside Terraform, " +
			"or one DSM lists as failed (its mount at boot failed), is mounted again by the next apply. " +
			"DSM lets the image file be deleted while it is mounted; the mount stays until it is unmounted. Remote CIFS and NFS " +
			"mounts are not managed.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The mount point's path.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"source": schema.StringAttribute{
				Description:   "Path of the image file, starting with its shared folder, such as `/vm/seed.iso`. Changing it mounts again.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"mount_point": schema.StringAttribute{
				Description:   "Path of the empty folder to mount the image on, such as `/vm/seed`. Changing it mounts again.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"auto_mount": schema.BoolAttribute{
				Description:   "Mount the image again when DSM starts. DSM has no way to change it in place, so changing it mounts again. Defaults to false.",
				Optional:      true,
				Computed:      true,
				Default:       booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"real_path": schema.StringAttribute{
				Description:   "The mount point's path on its volume, such as `/volume1/vm/seed`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *fileStationISOMountResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"mount_point": identityschema.StringAttribute{
				Description:       "Path of the mount point.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *fileStationISOMountResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *fileStationISOMountResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileStationISOMountResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for name, v := range map[string]types.String{"source": config.Source, "mount_point": config.MountPoint} {
		if !kit.Known(v) {
			continue
		}

		if why := dsmfilestation.CheckPath(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid path", name+" "+why+".")
		}
	}
}

func (r *fileStationISOMountResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationISOMountResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	source, point := plan.Source.ValueString(), plan.MountPoint.ValueString()

	folder, ok := r.checkMountPoint(ctx, point, &resp.Diagnostics)
	if !ok {
		return
	}

	img, found, err := dsmfilestation.Stat(ctx, c, source)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM image before mounting", err)
		return
	case !found || img.IsDir:
		resp.Diagnostics.AddAttributeError(path.Root("source"), "Image is missing", fmt.Sprintf("DSM has no file at %q to mount.", source))
		return
	}

	mounts, err := dsmfilestation.ListISOMounts(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM mounts", err)
		return
	}

	if mounts.ISOEnabled != nil && !*mounts.ISOEnabled {
		resp.Diagnostics.AddError("ISO mounts are turned off", "DSM does not allow mounting ISO images. Turn it on in File Station > Settings > Mount, then apply again.")
		return
	}

	writeErr := dsmfilestation.MountISO(ctx, c, source, point, plan.AutoMount.ValueBool())

	switch client.ErrorCode(writeErr) {
	case dsmfilestation.CodeNotEmpty:
		resp.Diagnostics.AddAttributeError(path.Root("mount_point"), "Mount point is not empty", fmt.Sprintf("Folder %q holds something now, or is already a mount point.", point))
		return
	case dsmfilestation.CodeMountFailed:
		resp.Diagnostics.AddAttributeError(path.Root("source"), "DSM could not mount the image", fmt.Sprintf("DSM could not mount %q: it may not be an ISO image.", source))
		return
	}

	if writeErr != nil && !client.OutcomeUnknown(writeErr) {
		kit.AddError(&resp.Diagnostics, "Mounting DSM image", writeErr)
		return
	}

	var (
		mounted dsmfilestation.Mount
		listed  bool
	)

	done, readErr := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		mounts, err := dsmfilestation.ListISOMounts(ctx, c)
		if err != nil {
			return false, err
		}

		mounted, listed = mounts.FindISO(folder.RealPath)

		return listed && !mounted.Failed(), nil
	})

	switch {
	case readErr != nil && writeErr == nil:
		kit.CreatedUnread(&resp.Diagnostics, "ISO mount", point, readErr)
		return
	case readErr != nil:
		kit.AddError(&resp.Diagnostics, "Mounting DSM image", writeErr)
		kit.AddError(&resp.Diagnostics, "Reading DSM mounts", readErr)
		resp.Diagnostics.AddError("An ISO mount may exist", fmt.Sprintf("DSM's answer was lost, and its mounts could not be read. Once DSM answers "+
			"again, check in File Station whether an image is mounted on %q: import the mount with an import block, or unmount it.", point))

		return
	case !done:
		if writeErr != nil {
			kit.AddError(&resp.Diagnostics, "Mounting DSM image", writeErr)
		}

		switch {
		case listed:
			resp.Diagnostics.AddError("DSM lists the mount as failed", fmt.Sprintf("DSM lists the ISO mount on %q as failed: nothing is mounted "+
				"there. Check the image in DSM; the next apply mounts it again.", point))
		case writeErr == nil:
			resp.Diagnostics.AddError("DSM accepted the mount, but did not show it", fmt.Sprintf("DSM lists no ISO mount on %q.", point))
		}

		return
	}

	// The answer was lost, and the mount there is of another image: someone
	// else's, made since the mount point was checked.
	if writeErr != nil && img.RealPath != "" && mounted.Source != "" && mounted.Source != img.RealPath {
		kit.AddError(&resp.Diagnostics, "Mounting DSM image", writeErr)
		resp.Diagnostics.AddAttributeError(path.Root("mount_point"), "Another image is mounted",
			fmt.Sprintf("DSM lists %q as the image mounted on %q, not %q. The provider never adopts a mount; import it with an import block, or unmount it.",
				mounted.Source, point, source))

		return
	}

	plan.ID, plan.RealPath = plan.MountPoint, types.StringValue(folder.RealPath)
	r.saveMount(ctx, &resp.State, resp.Identity, plan, mounted, &resp.Diagnostics)

	if writeErr != nil {
		kit.LostReply(&resp.Diagnostics, "ISO mount", point, false)
	}
}

// checkMountPoint reports a mount point that is missing, a file, already a
// mount point or not empty, and returns its entry otherwise.
func (r *fileStationISOMountResource) checkMountPoint(ctx context.Context, point string, diags *diag.Diagnostics) (dsmfilestation.Entry, bool) {
	c := r.data.Client

	e, found, err := dsmfilestation.Stat(ctx, c, point)
	if err != nil {
		kit.AddError(diags, "Reading DSM mount point", err)
		return e, false
	}

	switch {
	case !found || !e.IsDir:
		diags.AddAttributeError(path.Root("mount_point"), "Mount point is missing", fmt.Sprintf("DSM has no folder at %q. Create it first, for example with a synology_filestation_folder resource that this one refers to.", point))
		return e, false
	case e.MountPointType != nil && *e.MountPointType != "":
		diags.AddAttributeError(path.Root("mount_point"), "Already a mount point", fmt.Sprintf("%q is a mount point already. The provider never adopts one; import it with an import block instead.", point))
		return e, false
	}

	n, err := dsmfilestation.Count(ctx, c, point)
	if err != nil {
		kit.AddError(diags, "Listing DSM mount point", err)
		return e, false
	}

	if n > 0 {
		diags.AddAttributeError(path.Root("mount_point"), "Mount point is not empty", fmt.Sprintf("Folder %q holds %d entries; DSM mounts on an empty folder only.", point, n))
		return e, false
	}

	return e, true
}

func (r *fileStationISOMountResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fileStationISOMountResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	point := state.MountPoint.ValueString()

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, mountIdentityModel{MountPoint: state.MountPoint})...)
	}

	folder, found, err := dsmfilestation.Stat(ctx, c, point)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM mount point", err)
		return
	}

	if !found {
		if !holdOrForget(ctx, c, point, kit.Known(state.RealPath), &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		}

		return
	}

	mounts, err := dsmfilestation.ListISOMounts(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM mounts", err)
		return
	}

	m, mounted := mounts.FindISO(folder.RealPath)
	if !mounted {
		resp.State.RemoveResource(ctx)
		return
	}

	if m.Failed() {
		resp.Diagnostics.AddWarning("ISO mount failed",
			fmt.Sprintf("DSM lists the mount on %q as failed: its mount at boot failed, so nothing is mounted there. It is removed from state, "+
				"and the next apply mounts the image again.", point))
		resp.State.RemoveResource(ctx)

		return
	}

	state.Source, err = mountedSource(ctx, c, state.Source, m)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM image", err)
		return
	}

	state.ID, state.RealPath = state.MountPoint, types.StringValue(folder.RealPath)
	r.saveMount(ctx, &resp.State, resp.Identity, state, m, &resp.Diagnostics)
}

// mountedSource returns the image mounted as the resource's source: configured
// when DSM's list shows that image, otherwise the path of the one it shows, so
// that the difference plans a new mount. An import has no configured image.
func mountedSource(ctx context.Context, c *client.Client, configured types.String, mounted dsmfilestation.Mount) (types.String, error) {
	// DSM did not say which image it is.
	if mounted.Source == "" {
		return configured, nil
	}

	if kit.Known(configured) {
		at, err := volumePath(ctx, c, configured.ValueString())
		if err != nil {
			return configured, err
		}

		// Without a volume path, as while the image's shared folder is
		// unavailable, nothing shows another image.
		if at == "" || at == mounted.Source {
			return configured, nil
		}
	}

	if p, ok := dsmfilestation.NASPath(mounted.Source); ok {
		return types.StringValue(p), nil
	}

	return types.StringValue(mounted.Source), nil
}

// volumePath returns the path on its volume of the file p, or "" when DSM does
// not say. DSM lets an image be deleted while it is mounted: a missing file's
// path follows from its shared folder's.
func volumePath(ctx context.Context, c *client.Client, p string) (string, error) {
	e, found, err := dsmfilestation.Stat(ctx, c, p)
	if err != nil || found {
		return e.RealPath, err
	}

	root := dsmfilestation.ShareRoot(p)

	share, found, err := dsmfilestation.Stat(ctx, c, root)
	if err != nil || !found || share.RealPath == "" {
		return "", err
	}

	return share.RealPath + strings.TrimPrefix(p, root), nil
}

// saveMount writes m to state and its mount point to the identity, with the
// auto-mount setting DSM lists.
func (r *fileStationISOMountResource) saveMount(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m fileStationISOMountResourceModel, mounted dsmfilestation.Mount, diags *diag.Diagnostics) {
	if mounted.AutoMount != nil && (*mounted.AutoMount == "yes" || *mounted.AutoMount == "no") {
		m.AutoMount = types.BoolValue(*mounted.AutoMount == "yes")
	}

	if !kit.Known(m.AutoMount) {
		m.AutoMount = types.BoolValue(false)
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, mountIdentityModel{MountPoint: m.MountPoint})...)
	}
}

func (r *fileStationISOMountResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Every attribute DSM holds requires replacement; nothing reaches here.
	var plan fileStationISOMountResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *fileStationISOMountResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fileStationISOMountResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	point := state.MountPoint.ValueString()

	folder, found, err := dsmfilestation.Stat(ctx, c, point)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM mount point before unmounting", err)
		return
	}

	if !found {
		refuseWhileUnavailable(ctx, c, point, &resp.Diagnostics)
		return
	}

	isMounted := func(ctx context.Context) (bool, error) {
		mounts, err := dsmfilestation.ListISOMounts(ctx, c)
		if err != nil {
			return false, err
		}

		_, mounted := mounts.FindISO(folder.RealPath)

		return mounted, nil
	}

	mounted, err := isMounted(ctx)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM mounts before unmounting", err)
		return
	}

	if !mounted {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Unmounting DSM image",
		Err:     dsmfilestation.Unmount(ctx, c, point),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			mounted, err := isMounted(ctx)
			return !mounted, err
		},
		NotStored: fmt.Sprintf("DSM still lists an ISO mount on %q.", point),
	})
}

func (r *fileStationISOMountResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importBy(ctx, "mount_point", dsmfilestation.CheckPath, req, resp)
}

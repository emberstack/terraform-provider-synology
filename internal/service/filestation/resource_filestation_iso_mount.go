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
		if v.IsNull() || v.IsUnknown() {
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

	mounts, err := dsmfilestation.ListMounts(ctx, c)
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
		mounts, err := dsmfilestation.ListMounts(ctx, c)
		if err != nil {
			return false, err
		}

		mounted, listed = mounts.FindISO(folder.RealPath)

		return listed && !mounted.Failed(), nil
	})

	switch {
	case readErr != nil:
		if writeErr != nil {
			kit.AddError(&resp.Diagnostics, "Mounting DSM image", writeErr)
		}

		kit.CreatedUnread(&resp.Diagnostics, "ISO mount", point, readErr)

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

	plan.ID = plan.MountPoint
	plan.RealPath = types.StringValue(folder.RealPath)
	r.setState(ctx, resp.Identity, &plan, mounted, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)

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
		seen := !state.RealPath.IsNull() && !state.RealPath.IsUnknown()
		if !holdOrForget(ctx, c, point, seen, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		}

		return
	}

	mounts, err := dsmfilestation.ListMounts(ctx, c)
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

	state.ID, state.RealPath = state.MountPoint, types.StringValue(folder.RealPath)
	r.setState(ctx, resp.Identity, &state, m, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// setState takes the image and auto-mount setting from DSM's list, and sets
// the identity. A list entry whose source is not a NAS path keeps the
// configured one.
func (r *fileStationISOMountResource) setState(ctx context.Context, identity *tfsdk.ResourceIdentity, m *fileStationISOMountResourceModel, mounted dsmfilestation.Mount, diags *diag.Diagnostics) {
	if p, ok := nasPath(mounted.Source); ok {
		m.Source = types.StringValue(p)
	}

	if mounted.AutoMount != nil && (*mounted.AutoMount == "yes" || *mounted.AutoMount == "no") {
		m.AutoMount = types.BoolValue(*mounted.AutoMount == "yes")
	}

	if m.AutoMount.IsNull() || m.AutoMount.IsUnknown() {
		m.AutoMount = types.BoolValue(false)
	}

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
		mounts, err := dsmfilestation.ListMounts(ctx, c)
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
	p := req.ID
	if p == "" && req.Identity != nil {
		var identity mountIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		p = identity.MountPoint.ValueString()
	}

	if why := dsmfilestation.CheckPath(p); why != "" {
		resp.Diagnostics.AddError("Invalid import path", "The mount point to import starts with its shared folder; it "+why+".")
		return
	}

	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("mount_point"), path.Root("mount_point"), req, resp)
}

// nasPath turns DSM's volume path, such as /volume1/share/a, into the NAS
// path /share/a, as DSM's own mount manager does.
func nasPath(volumePath string) (string, bool) {
	rest, ok := strings.CutPrefix(volumePath, "/volume")
	if !ok {
		return "", false
	}

	i := strings.Index(rest, "/")
	if i < 1 {
		return "", false
	}

	p := rest[i:]

	return p, dsmfilestation.CheckPath(p) == ""
}

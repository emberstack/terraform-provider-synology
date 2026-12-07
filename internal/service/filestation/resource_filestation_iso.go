package filestation

import (
	"context"
	"encoding/base64"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/iso"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*fileStationISOResource)(nil)
	_ resource.ResourceWithImportState    = (*fileStationISOResource)(nil)
	_ resource.ResourceWithIdentity       = (*fileStationISOResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*fileStationISOResource)(nil)
	_ resource.ResourceWithValidateConfig = (*fileStationISOResource)(nil)
)

// NewFileStationISOResource returns the synology_filestation_iso resource.
func NewFileStationISOResource() resource.Resource {
	return &fileStationISOResource{}
}

type fileStationISOResource struct {
	data *kit.ProviderData
}

type fileStationISOResourceModel struct {
	imageModel
	VolumeLabel types.String `tfsdk:"volume_label"`
	Files       types.Map    `tfsdk:"files"`
	FilesBase64 types.Map    `tfsdk:"files_base64"`
}

func (r *fileStationISOResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_filestation_iso"
	resp.ResourceBehavior.MutableIdentity = true
}

func (r *fileStationISOResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := imageAttributes("data")
	attrs["volume_label"] = schema.StringAttribute{
		Description: fmt.Sprintf("The image's volume label: 1 to %d letters, digits, underscores or hyphens, kept as given.", iso.MaxLabel),
		Required:    true,
	}
	attrs["files"] = schema.MapAttribute{
		Description: fmt.Sprintf("Text files of the image, by path relative to its root, such as `config/app.yaml`; folders are made "+
			"for each path's parents. Names keep their case and characters (Joliet); each is at most %d characters of the Basic "+
			"Multilingual Plane, without a control character or any of `* : ; ? \\`, and paths lie at most %d levels deep.", iso.MaxName, iso.MaxDepth),
		ElementType: types.StringType,
		Optional:    true,
	}
	attrs["files_base64"] = schema.MapAttribute{
		Description: "Binary files of the image, by path, in standard base64 with padding, as `filebase64()` produces. A path may " +
			"appear in `files` or `files_base64`, not both.",
		ElementType: types.StringType,
		Optional:    true,
	}

	resp.Schema = schema.Schema{
		Description: "An ISO 9660 image in a shared folder (File Station), built by the provider from the files given, for a virtual " +
			"machine or an ISO mount. The image has a primary volume with short upper-case names and a Joliet volume that keeps " +
			"every name exactly; Linux and Windows read the Joliet names. It is deterministic: the same label and files always " +
			"give the same bytes, so `md5` is known at plan time and a change outside Terraform shows as a diff. Creating refuses " +
			"a file that already exists (import it instead); changing `path` renames or moves the file in place. Importing reads " +
			"the image's digest only, so the next plan updates it in place, and uploads nothing when DSM's image already matches. " +
			"Images up to 16 MiB.",
		Attributes: attrs,
	}
}

func (r *fileStationISOResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	imageIdentitySchema(resp)
}

func (r *fileStationISOResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *fileStationISOResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileStationISOResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkPath(config.Path, &resp.Diagnostics)

	if !config.VolumeLabel.IsNull() && !config.VolumeLabel.IsUnknown() {
		if why := iso.CheckLabel(config.VolumeLabel.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("volume_label"), "Invalid volume label", "volume_label "+why+".")
		}
	}

	r.files(ctx, config, &resp.Diagnostics)
}

// files returns the image's files, and whether all are known. Invalid paths,
// a path in both maps and invalid base64 are attribute errors.
func (r *fileStationISOResource) files(ctx context.Context, m fileStationISOResourceModel, diags *diag.Diagnostics) ([]iso.File, bool) {
	if m.Files.IsUnknown() || m.FilesBase64.IsUnknown() {
		return nil, false
	}

	var text, binary map[string]types.String
	diags.Append(m.Files.ElementsAs(ctx, &text, true)...)
	diags.Append(m.FilesBase64.ElementsAs(ctx, &binary, true)...)

	if diags.HasError() {
		return nil, false
	}

	var out []iso.File

	known := true

	for name, attr := range map[string]map[string]types.String{"files": text, "files_base64": binary} {
		for p, v := range attr {
			if why := iso.CheckPath(p); why != "" {
				diags.AddAttributeError(path.Root(name).AtMapKey(p), "Invalid image path", fmt.Sprintf("Path %q %s.", p, why))
				continue
			}

			if _, both := text[p]; both && name == "files_base64" {
				diags.AddAttributeError(path.Root("files_base64").AtMapKey(p), "Path given twice", fmt.Sprintf("Path %q is in both files and files_base64.", p))
				continue
			}

			if v.IsUnknown() {
				known = false
				continue
			}

			data := []byte(v.ValueString())

			if name == "files_base64" {
				b, err := base64.StdEncoding.DecodeString(v.ValueString())
				if err != nil {
					diags.AddAttributeError(path.Root("files_base64").AtMapKey(p), "Invalid base64", "Each value of files_base64 must be standard base64 with padding.")
					continue
				}

				data = b
			}

			out = append(out, iso.File{Path: p, Data: data})
		}
	}

	return out, known
}

// build returns the image for m, and whether every input is known.
func (r *fileStationISOResource) build(ctx context.Context, m fileStationISOResourceModel, diags *diag.Diagnostics) ([]byte, bool) {
	files, known := r.files(ctx, m, diags)
	if !known || m.VolumeLabel.IsUnknown() || diags.HasError() {
		return nil, false
	}

	img, err := iso.Build(m.VolumeLabel.ValueString(), files)
	if err != nil {
		diags.AddError("Cannot build the image", err.Error())
		return nil, false
	}

	return img, true
}

func (r *fileStationISOResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan fileStationISOResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	var prior *imageModel

	if !req.State.Raw.IsNull() {
		var state fileStationISOResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		prior = &state.imageModel
	}

	if resp.Diagnostics.HasError() {
		return
	}

	img, known := r.build(ctx, plan, &resp.Diagnostics)
	planImage(&plan.imageModel, prior, img, known, false, false, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

func (r *fileStationISOResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationISOResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	img, _ := r.build(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	if createImage(ctx, r.data.Client, &plan.imageModel, img, false, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		setImageIdentity(ctx, resp.Identity, plan.Path, &resp.Diagnostics)
	}
}

func (r *fileStationISOResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fileStationISOResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	setImageIdentity(ctx, resp.Identity, state.Path, &resp.Diagnostics)

	if readImage(ctx, r.data.Client, &state.imageModel, false, func() { resp.State.RemoveResource(ctx) }, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
}

func (r *fileStationISOResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state fileStationISOResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	img, _ := r.build(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	saved := func(m imageModel) {
		moved := state
		moved.imageModel = m
		resp.Diagnostics.Append(resp.State.Set(ctx, moved)...)
		setImageIdentity(ctx, resp.Identity, m.Path, &resp.Diagnostics)
	}

	if updateImage(ctx, r.data, &plan.imageModel, &state.imageModel, img, false, false, saved, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		setImageIdentity(ctx, resp.Identity, plan.Path, &resp.Diagnostics)
	}
}

func (r *fileStationISOResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fileStationISOResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deleteFile(ctx, r.data, state.Path.ValueString(), state.CreatedTime, &resp.Diagnostics)
}

func (r *fileStationISOResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importPath(ctx, req, resp)
}

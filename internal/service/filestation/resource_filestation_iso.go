package filestation

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"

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
	imageResource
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
			"Images up to 16 MiB. " + moveLimits("image", "with its configured content"),
		Attributes: attrs,
	}
}

func (r *fileStationISOResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileStationISOResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkPath(config.Path, &resp.Diagnostics)

	if kit.Known(config.VolumeLabel) {
		if why := iso.CheckLabel(config.VolumeLabel.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("volume_label"), "Invalid volume label", "volume_label "+why+".")
		}
	}

	r.files(ctx, config, &resp.Diagnostics)
}

// files returns the image's files, and whether all are known. Invalid paths,
// a path given twice or below another file, and invalid base64 are attribute
// errors.
func (r *fileStationISOResource) files(ctx context.Context, m fileStationISOResourceModel, diags *diag.Diagnostics) ([]iso.File, bool) {
	if m.Files.IsUnknown() || m.FilesBase64.IsUnknown() {
		return nil, false
	}

	// Errors of other attributes, which diags may hold, do not hide those of
	// the files.
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	var text, binary map[string]types.String
	own.Append(m.Files.ElementsAs(ctx, &text, true)...)
	own.Append(m.FilesBase64.ElementsAs(ctx, &binary, true)...)

	if own.HasError() {
		return nil, false
	}

	var (
		out   []iso.File
		paths []string
	)

	allKnown := true
	at := map[string]path.Path{}

	for _, name := range []string{"files", "files_base64"} {
		attr, encoded := text, name == "files_base64"
		if encoded {
			attr = binary
		}

		for _, p := range slices.Sorted(maps.Keys(attr)) {
			key := path.Root(name).AtMapKey(p)

			if why := iso.CheckPath(p); why != "" {
				own.AddAttributeError(key, "Invalid image path", fmt.Sprintf("Path %q %s.", p, why))
				continue
			}

			if _, both := at[p]; both {
				own.AddAttributeError(key, "Path given twice", fmt.Sprintf("Path %q is in both files and files_base64.", p))
				continue
			}

			at[p] = key
			paths = append(paths, p)

			v := attr[p]
			if v.IsUnknown() {
				allKnown = false
				continue
			}

			data := []byte(v.ValueString())

			if encoded {
				b, err := base64.StdEncoding.DecodeString(v.ValueString())
				if err != nil {
					own.AddAttributeError(key, "Invalid base64", "Each value of files_base64 must be standard base64 with padding.")
					continue
				}

				data = b
			}

			out = append(out, iso.File{Path: p, Data: data})
		}
	}

	if p, why := iso.CheckTree(paths); why != "" {
		own.AddAttributeError(at[p], "Invalid image path", fmt.Sprintf("Path %q %s.", p, why))
	}

	return out, allKnown
}

// build returns the image for m, once every input is known.
func (r *fileStationISOResource) build(ctx context.Context, m fileStationISOResourceModel, diags *diag.Diagnostics) imageContent {
	files, allKnown := r.files(ctx, m, diags)
	if !allKnown || m.VolumeLabel.IsUnknown() || diags.HasError() {
		return imageContent{}
	}

	img, err := iso.Build(m.VolumeLabel.ValueString(), files)
	if err != nil {
		kit.AddError(diags, "Cannot build the image", err)
		return imageContent{}
	}

	return imageContent{bytes: img, known: true}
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

	planImage(&plan.imageModel, prior, r.build(ctx, plan, &resp.Diagnostics), &resp.Diagnostics)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

func (r *fileStationISOResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationISOResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	content := r.build(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	if createImage(ctx, r.data.Client, &plan.imageModel, content, &resp.Diagnostics) {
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

	if readImage(ctx, r.data.Client, &state.imageModel, imageContent{}, func() { resp.State.RemoveResource(ctx) }, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
}

func (r *fileStationISOResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state fileStationISOResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	content := r.build(ctx, plan, &resp.Diagnostics)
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

	if updateImage(ctx, r.data, &plan.imageModel, &state.imageModel, content, saved, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		setImageIdentity(ctx, resp.Identity, plan.Path, &resp.Diagnostics)
	}
}

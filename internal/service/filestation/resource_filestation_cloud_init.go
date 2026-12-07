package filestation

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/iso"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*fileStationCloudInitResource)(nil)
	_ resource.ResourceWithImportState    = (*fileStationCloudInitResource)(nil)
	_ resource.ResourceWithIdentity       = (*fileStationCloudInitResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*fileStationCloudInitResource)(nil)
	_ resource.ResourceWithValidateConfig = (*fileStationCloudInitResource)(nil)
)

// cloudInitLabel is the volume label cloud-init's NoCloud data source looks
// for.
const cloudInitLabel = "cidata"

// NewFileStationCloudInitResource returns the synology_filestation_cloud_init
// resource.
func NewFileStationCloudInitResource() resource.Resource {
	return &fileStationCloudInitResource{}
}

type fileStationCloudInitResource struct {
	data *kit.ProviderData
}

type fileStationCloudInitResourceModel struct {
	imageModel
	UserData          types.String `tfsdk:"user_data"`
	UserDataWO        types.String `tfsdk:"user_data_wo"`
	UserDataWOVersion types.Int64  `tfsdk:"user_data_wo_version"`
	MetaData          types.String `tfsdk:"meta_data"`
	NetworkConfig     types.String `tfsdk:"network_config"`
	VendorData        types.String `tfsdk:"vendor_data"`
}

func (m fileStationCloudInitResourceModel) writeOnly() bool {
	return !m.UserDataWOVersion.IsNull()
}

// resends reports whether m builds and uploads the image that state holds
// again. Write-only user data has no digest to compare, so the image goes
// again whenever its version or any other file changes; with plain user data
// the digest decides as well.
func (m fileStationCloudInitResourceModel) resends(state fileStationCloudInitResourceModel) bool {
	return !m.UserDataWOVersion.Equal(state.UserDataWOVersion) || !m.MetaData.Equal(state.MetaData) ||
		!m.NetworkConfig.Equal(state.NetworkConfig) || !m.VendorData.Equal(state.VendorData)
}

func (r *fileStationCloudInitResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_filestation_cloud_init"
	resp.ResourceBehavior.MutableIdentity = true
}

func (r *fileStationCloudInitResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := imageAttributes("seed")
	attrs["user_data"] = schema.StringAttribute{
		Description: "The `user-data` file, stored as given: a `#cloud-config` document, a script, or anything else cloud-init " +
			"reads; nothing is added. Stored in state. Set `user_data` or `user_data_wo`.",
		Optional: true,
	}
	attrs["user_data_wo"] = schema.StringAttribute{
		Description: "The `user-data` file, write-only: Terraform never stores this value in plan or state, and no digest of the " +
			"image is kept, so an edit made outside Terraform is not detected. Sent on create, whenever `user_data_wo_version` changes, and " +
			"with the image built again when `meta_data`, `network_config` or `vendor_data` changes.",
		Optional:  true,
		Sensitive: true,
		WriteOnly: true,
	}
	attrs["user_data_wo_version"] = schema.Int64Attribute{
		Description: "Version of `user_data_wo`. Change it to build and upload the image again. Required with `user_data_wo`.",
		Optional:    true,
	}
	attrs["meta_data"] = schema.StringAttribute{
		Description: "The `meta-data` file, such as `instance-id: vm-1`. NoCloud needs the file, so it is written empty when this is not set.",
		Optional:    true,
	}
	attrs["network_config"] = schema.StringAttribute{
		Description: "The `network-config` file, in cloud-init's network configuration format. Left out of the image when not set.",
		Optional:    true,
	}
	attrs["vendor_data"] = schema.StringAttribute{
		Description: "The `vendor-data` file. Left out of the image when not set.",
		Optional:    true,
	}

	resp.Schema = schema.Schema{
		Description: "A cloud-init NoCloud seed image in a shared folder (File Station): an ISO 9660 image labelled `cidata` holding " +
			"`user-data`, `meta-data` and, when set, `network-config` and `vendor-data`, for a virtual machine to boot with. The " +
			"provider builds the image itself, deterministically: the same input always gives the same bytes, so `md5` is known at " +
			"plan time and a change outside Terraform shows as a diff. Creating refuses a file that already exists (import it " +
			"instead); changing `path` renames or moves the file in place. Importing reads the image's digest only, so the next " +
			"plan updates it in place, and uploads nothing when DSM's image already matches. Images up to 16 MiB.",
		Attributes: attrs,
	}
}

func (r *fileStationCloudInitResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	imageIdentitySchema(resp)
}

func (r *fileStationCloudInitResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *fileStationCloudInitResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileStationCloudInitResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkPath(config.Path, &resp.Diagnostics)

	hasPlain, hasWO := !config.UserData.IsNull(), !config.UserDataWO.IsNull()

	switch {
	case hasPlain && hasWO:
		resp.Diagnostics.AddAttributeError(path.Root("user_data"), "Conflicting user data", "Set user_data or user_data_wo, not both.")
	case !hasPlain && !hasWO:
		resp.Diagnostics.AddAttributeError(path.Root("user_data"), "Missing user data", "Set user_data, or user_data_wo with user_data_wo_version.")
	case hasWO && config.UserDataWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("user_data_wo_version"), "Missing user_data_wo_version",
			"user_data_wo is never stored, so the provider sends it only when user_data_wo_version changes. Set it, for example to 1.")
	case !hasWO && !config.UserDataWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("user_data_wo_version"), "user_data_wo_version without user_data_wo",
			"user_data_wo_version only applies to user_data_wo.")
	}
}

// build returns the seed image for m, with write-only user data read from
// config, and whether every input is known.
func (r *fileStationCloudInitResource) build(ctx context.Context, config tfsdk.Config, m fileStationCloudInitResourceModel, diags *diag.Diagnostics) ([]byte, bool) {
	userData := m.UserData
	if m.writeOnly() {
		userData = writeOnlyValue(ctx, config, "user_data_wo", diags)
	}

	for _, v := range []types.String{userData, m.MetaData, m.NetworkConfig, m.VendorData} {
		if v.IsUnknown() {
			return nil, false
		}
	}

	files := []iso.File{
		{Path: "user-data", Data: []byte(userData.ValueString())},
		{Path: "meta-data", Data: []byte(m.MetaData.ValueString())},
	}

	if !m.NetworkConfig.IsNull() {
		files = append(files, iso.File{Path: "network-config", Data: []byte(m.NetworkConfig.ValueString())})
	}

	if !m.VendorData.IsNull() {
		files = append(files, iso.File{Path: "vendor-data", Data: []byte(m.VendorData.ValueString())})
	}

	img, err := iso.Build(cloudInitLabel, files)
	if err != nil {
		diags.AddError("Cannot build the image", err.Error())
		return nil, false
	}

	return img, true
}

func (r *fileStationCloudInitResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan fileStationCloudInitResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	var state *fileStationCloudInitResourceModel
	if !req.State.Raw.IsNull() {
		state = &fileStationCloudInitResourceModel{}
		resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	}

	if resp.Diagnostics.HasError() {
		return
	}

	img, known := r.build(ctx, req.Config, plan, &resp.Diagnostics)

	var prior *imageModel
	resend := true

	if state != nil {
		prior = &state.imageModel
		resend = plan.resends(*state)
	}

	planImage(&plan.imageModel, prior, img, known, plan.writeOnly(), resend, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

func (r *fileStationCloudInitResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationCloudInitResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	img, _ := r.build(ctx, req.Config, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	if createImage(ctx, r.data.Client, &plan.imageModel, img, plan.writeOnly(), &resp.Diagnostics) {
		plan.UserDataWO = types.StringNull()
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		setImageIdentity(ctx, resp.Identity, plan.Path, &resp.Diagnostics)
	}
}

func (r *fileStationCloudInitResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fileStationCloudInitResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	setImageIdentity(ctx, resp.Identity, state.Path, &resp.Diagnostics)

	if readImage(ctx, r.data.Client, &state.imageModel, state.writeOnly(), func() { resp.State.RemoveResource(ctx) }, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
}

func (r *fileStationCloudInitResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state fileStationCloudInitResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	img, _ := r.build(ctx, req.Config, plan, &resp.Diagnostics)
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

	resend := plan.resends(state)
	if updateImage(ctx, r.data, &plan.imageModel, &state.imageModel, img, plan.writeOnly(), resend, saved, &resp.Diagnostics) {
		plan.UserDataWO = types.StringNull()
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		setImageIdentity(ctx, resp.Identity, plan.Path, &resp.Diagnostics)
	}
}

func (r *fileStationCloudInitResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fileStationCloudInitResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deleteFile(ctx, r.data, state.Path.ValueString(), state.CreatedTime, &resp.Diagnostics)
}

func (r *fileStationCloudInitResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importPath(ctx, req, resp)
}

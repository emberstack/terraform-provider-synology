package filestation

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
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
	_ resource.ResourceWithConfigure      = (*fileStationFileResource)(nil)
	_ resource.ResourceWithImportState    = (*fileStationFileResource)(nil)
	_ resource.ResourceWithIdentity       = (*fileStationFileResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*fileStationFileResource)(nil)
	_ resource.ResourceWithValidateConfig = (*fileStationFileResource)(nil)
)

// NewFileStationFileResource returns the synology_filestation_file resource.
func NewFileStationFileResource() resource.Resource {
	return &fileStationFileResource{}
}

type fileStationFileResource struct {
	data *kit.ProviderData
}

type fileStationFileResourceModel struct {
	ID               types.String `tfsdk:"id"`
	Path             types.String `tfsdk:"path"`
	Content          types.String `tfsdk:"content"`
	ContentBase64    types.String `tfsdk:"content_base64"`
	ContentWO        types.String `tfsdk:"content_wo"`
	ContentBase64WO  types.String `tfsdk:"content_base64_wo"`
	ContentWOVersion types.Int64  `tfsdk:"content_wo_version"`
	CreateParents    types.Bool   `tfsdk:"create_parents"`
	RealPath         types.String `tfsdk:"real_path"`
	Size             types.Int64  `tfsdk:"size"`
	MD5              types.String `tfsdk:"md5"`
	CreatedTime      types.String `tfsdk:"created_time"`
}

// plain reports whether the content is kept in state.
func (m fileStationFileResourceModel) plain() bool {
	return !m.Content.IsNull() || !m.ContentBase64.IsNull()
}

// stateBytes returns the content state holds, and whether it holds any.
func (m fileStationFileResourceModel) stateBytes() ([]byte, bool) {
	switch {
	case !m.Content.IsNull() && !m.Content.IsUnknown():
		return []byte(m.Content.ValueString()), true
	case !m.ContentBase64.IsNull() && !m.ContentBase64.IsUnknown():
		b, err := base64.StdEncoding.DecodeString(m.ContentBase64.ValueString())
		return b, err == nil
	}

	return nil, false
}

func (r *fileStationFileResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_filestation_file"
	// A move changes the path, which is the identity.
	resp.ResourceBehavior.MutableIdentity = true
}

func (r *fileStationFileResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	limit := client.SizeText(client.MaxTransferBytes)

	resp.Schema = schema.Schema{
		Description: "A file inside a shared folder (File Station), up to " + limit + ", from text (`content`), binary content " +
			"(`content_base64`), or either of them write-only (`content_wo`, `content_base64_wo`). Creating refuses a file that " +
			"already exists (import it instead). Every write is read back and compared: files up to 1 MiB byte for byte, larger " +
			"ones by DSM's MD5 digest. With `content` or `content_base64`, an edit made outside Terraform shows as a diff; with the " +
			"write-only forms, it is not detected. Changing `path` renames or moves the file in place, also into another shared " +
			"folder. A file deleted outside Terraform is created again; while its shared folder is unavailable, it stays in state " +
			"unchanged and cannot be deleted. Importing reads the file from DSM into state: valid UTF-8 into `content`, anything else " +
			"into `content_base64`, even for a file meant for a write-only form; to keep a secret file out of state, delete it and let " +
			"Terraform create it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The file's path.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"path": schema.StringAttribute{
				Description: "Path of the file, starting with its shared folder, such as `/docker/app/config.yaml`. Changing it renames " +
					"or moves the file; the destination folder must exist and the new path must be free. " +
					moveLimits("file", "with its configured content"),
				Required: true,
			},
			"content": schema.StringAttribute{
				Description: "Content of the file as text, stored in state. Set exactly one of `content`, `content_base64`, `content_wo` " +
					"and `content_base64_wo`. A file that is not valid UTF-8 reads back with replacement characters and shows as a diff; " +
					"use `content_base64` for binary content.",
				Optional: true,
			},
			"content_base64": schema.StringAttribute{
				Description: "Content of the file in standard base64 with padding, as `filebase64()` and `base64encode()` produce, " +
					"stored in state. Use it for binary content.",
				Optional: true,
			},
			"content_wo": schema.StringAttribute{
				Description: "Content of the file as text, write-only: Terraform never stores this value in plan or state. Sent on " +
					"create and whenever `content_wo_version` changes. An import still reads the file into state.",
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
			},
			"content_base64_wo": schema.StringAttribute{
				Description: "Content of the file in standard base64, write-only: Terraform never stores this value in plan or state. " +
					"Sent on create and whenever `content_wo_version` changes.",
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
			},
			"content_wo_version": schema.Int64Attribute{
				Description: "Version of `content_wo` or `content_base64_wo`. Change it to send the content again. Required with them.",
				Optional:    true,
			},
			"create_parents": schema.BoolAttribute{
				Description: "Create missing parent folders when creating the file. Folders created that way are not managed by Terraform. Defaults to false.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"real_path": schema.StringAttribute{
				Description:   "The file's path on its volume, such as `/volume1/docker/app/config.yaml`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"size": schema.Int64Attribute{
				Description: "The file's size in bytes, as DSM reports it.",
				Computed:    true,
			},
			"md5": schema.StringAttribute{
				Description: "Lowercase hex MD5 digest of the file's content, known at plan time from `content` or `content_base64`. " +
					"Null with the write-only forms: no digest of write-only content is kept.",
				Computed: true,
			},
			"created_time": schema.StringAttribute{
				Description: "When DSM created the file, in RFC 3339 UTC. A rename or move keeps it (a move to another shared folder plans it as " +
					"known after the move, since DSM copies between volumes); the provider uses it to recognise " +
					"a file that a parent folder's move took to its new path: by it alone for write-only content, and together " +
					"with the content when the file is found half way through a move. An update that uploads no content returns the " +
					"`created_time`, `real_path` and `size` it planned, so a plan made with `-refresh=false` after a change in DSM still " +
					"applies, and the next refresh shows the change.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *fileStationFileResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"path": identityschema.StringAttribute{
				Description:       "Path of the file.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *fileStationFileResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *fileStationFileResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileStationFileResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkPath(config.Path, &resp.Diagnostics)

	forms := map[string]types.String{
		"content": config.Content, "content_base64": config.ContentBase64, "content_wo": config.ContentWO, "content_base64_wo": config.ContentBase64WO,
	}

	var set []string
	for _, name := range []string{"content", "content_base64", "content_wo", "content_base64_wo"} {
		if !forms[name].IsNull() {
			set = append(set, name)
		}
	}

	writeOnly := !config.ContentWO.IsNull() || !config.ContentBase64WO.IsNull()

	switch {
	case len(set) > 1:
		resp.Diagnostics.AddAttributeError(path.Root(set[1]), "Conflicting content", "Set exactly one of content, content_base64, content_wo and content_base64_wo; "+
			"this configuration sets "+strings.Join(set, " and ")+".")
	case len(set) == 0:
		resp.Diagnostics.AddAttributeError(path.Root("content"), "Missing content", "Set content or content_base64, or content_wo or content_base64_wo with content_wo_version.")
	case writeOnly && config.ContentWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("content_wo_version"), "Missing content_wo_version",
			"Write-only content is never stored, so the provider sends it only when content_wo_version changes. Set it, for example to 1.")
	case !writeOnly && !config.ContentWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("content_wo_version"), "content_wo_version without write-only content",
			"content_wo_version only applies to content_wo and content_base64_wo. Remove it, or move the content to a write-only attribute.")
	}

	for _, name := range []string{"content", "content_wo"} {
		if v := forms[name]; !v.IsNull() && !v.IsUnknown() && len(v.ValueString()) > client.MaxTransferBytes {
			resp.Diagnostics.AddAttributeError(path.Root(name), "File too large", "The provider manages files up to "+client.SizeText(client.MaxTransferBytes)+".")
		}
	}

	for _, name := range []string{"content_base64", "content_base64_wo"} {
		v := forms[name]
		if v.IsNull() || v.IsUnknown() {
			continue
		}

		decoded, err := base64.StdEncoding.DecodeString(v.ValueString())
		switch {
		case err != nil:
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid base64", name+" must be standard base64 with padding, as filebase64() produces.")
		case len(decoded) > client.MaxTransferBytes:
			resp.Diagnostics.AddAttributeError(path.Root(name), "File too large", "The provider manages files up to "+client.SizeText(client.MaxTransferBytes)+".")
		}
	}
}

func (r *fileStationFileResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan fileStationFileResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state *fileStationFileResourceModel
	if !req.State.Raw.IsNull() {
		state = &fileStationFileResourceModel{}
		resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	}

	if resp.Diagnostics.HasError() {
		return
	}

	switch b, known := plannedBytes(plan); {
	case plan.plain() && known:
		plan.Size, plan.MD5 = types.Int64Value(int64(len(b))), types.StringValue(md5Hex(b))
	case plan.plain():
		plan.Size, plan.MD5 = types.Int64Unknown(), types.StringUnknown()
	default:
		plan.MD5 = types.StringNull()
		plan.Size = types.Int64Unknown()

		if state != nil && plan.ContentWOVersion.Equal(state.ContentWOVersion) && !state.plain() {
			plan.Size = state.Size
		}
	}

	if state != nil {
		movePlan(state.Path, plan.Path, &plan.ID, &plan.RealPath, &plan.CreatedTime, &resp.Diagnostics)

		// DSM replaces a file it is sent again, with a new creation time.
		if !contentUnchanged(plan, *state) {
			plan.CreatedTime = types.StringUnknown()
		}
	}

	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

// movePlan plans a changed path: the id follows it, and the real path is
// known after the move. A move to another shared folder may be a copy, when
// the two lie on different volumes, so the creation time is known after it.
func movePlan(oldPath, newPath types.String, id, realPath, createdTime *types.String, diags *diag.Diagnostics) {
	if newPath.Equal(oldPath) {
		return
	}

	*id = newPath
	*realPath = types.StringUnknown()

	if newPath.IsUnknown() || dsmfilestation.CheckPath(newPath.ValueString()) != "" || dsmfilestation.CheckPath(oldPath.ValueString()) != "" {
		*createdTime = types.StringUnknown()
		return
	}

	// No time in state (as for a folder imported while mounted) is DSM's to
	// fill in after the move.
	if createdTime.IsNull() || dsmfilestation.ShareRoot(newPath.ValueString()) != dsmfilestation.ShareRoot(oldPath.ValueString()) {
		*createdTime = types.StringUnknown()
	}

	checkMoveTarget(oldPath.ValueString(), newPath.ValueString(), diags)
}

// plannedBytes returns the bytes content or content_base64 asks for, and
// whether they are known.
func plannedBytes(m fileStationFileResourceModel) ([]byte, bool) {
	if m.Content.IsUnknown() || m.ContentBase64.IsUnknown() {
		return nil, false
	}

	return m.stateBytes()
}

// desired returns the bytes the configuration asks for. Write-only values
// live in the configuration only.
func desired(ctx context.Context, config tfsdk.Config, plan fileStationFileResourceModel, diags *diag.Diagnostics) []byte {
	if b, ok := plannedBytes(plan); ok {
		return b
	}

	var wo, woBase64 types.String
	diags.Append(config.GetAttribute(ctx, path.Root("content_wo"), &wo)...)
	diags.Append(config.GetAttribute(ctx, path.Root("content_base64_wo"), &woBase64)...)

	if !woBase64.IsNull() {
		b, err := base64.StdEncoding.DecodeString(woBase64.ValueString())
		if err != nil {
			diags.AddAttributeError(path.Root("content_base64_wo"), "Invalid base64", "content_base64_wo must be standard base64 with padding.")
		}

		return b
	}

	return []byte(wo.ValueString())
}

func (r *fileStationFileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationFileResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	content := desired(ctx, req.Config, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	if e := writeNewFile(ctx, r.data.Client, plan.Path.ValueString(), content, plan.CreateParents.ValueBool(), &resp.Diagnostics); e != nil {
		setFileState(ctx, &resp.State, resp.Identity, plan, *e, content, &resp.Diagnostics)
	}
}

func (r *fileStationFileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fileStationFileResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	e, found, err := dsmfilestation.Stat(ctx, c, state.Path.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM file", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, pathIdentityModel{Path: state.Path})...)
		}

		// A file seen before (it has a real path; an import has none) stays
		// while its shared folder is unavailable.
		seen := !state.RealPath.IsNull() && !state.RealPath.IsUnknown()
		if holdOrForget(ctx, c, state.Path.ValueString(), seen, &resp.Diagnostics) {
			return
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if e.IsDir {
		resp.Diagnostics.AddError("A folder is where the file was", fmt.Sprintf("%q is a folder on DSM, not a file. Remove it in DSM, or remove this resource from Terraform.", e.Path))
		return
	}

	if state.CreateParents.IsNull() || state.CreateParents.IsUnknown() {
		state.CreateParents = types.BoolValue(false)
	}

	// Write-only content is never compared: no copy or digest of it is kept.
	// Plain content, and an import, which has none, read DSM's content.
	imported := !state.plain() && state.ContentWOVersion.IsNull()
	if !state.plain() && !imported {
		setFileState(ctx, &resp.State, resp.Identity, state, e, nil, &resp.Diagnostics)
		return
	}

	if !checkFileSize(e, &resp.Diagnostics) {
		return
	}

	have, _ := state.stateBytes()

	same := false
	if !imported {
		same, err = fileHolds(ctx, c, e, have)
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM file content", err)
			return
		}
	}

	if !same {
		got, err := dsmfilestation.Download(ctx, c, e.Path)
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM file content", err)
			return
		}

		have = got

		switch {
		case imported && utf8.Valid(got), !state.Content.IsNull():
			// Terraform strings are UTF-8; a file that is not still shows
			// as a difference.
			state.Content = types.StringValue(strings.ToValidUTF8(string(got), "�"))
		default:
			state.ContentBase64 = types.StringValue(base64.StdEncoding.EncodeToString(got))
		}
	}

	setFileState(ctx, &resp.State, resp.Identity, state, e, have, &resp.Diagnostics)
}

func (r *fileStationFileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state fileStationFileResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	content := desired(ctx, req.Config, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	p := state.Path.ValueString()

	if !plan.Path.Equal(state.Path) {
		moved, ok := relocate(ctx, r.data, p, plan.Path.ValueString(), false, r.sameFile(c, state), &resp.Diagnostics)
		if !ok {
			if moved.Path != "" {
				// The move stopped with the file away from its path in state:
				// state follows it.
				have, _ := state.stateBytes()
				setFileState(ctx, &resp.State, resp.Identity, state, moved, have, &resp.Diagnostics)
			}

			return
		}

		// State follows the file at once, so a failed content update below
		// keeps the new path.
		have, _ := state.stateBytes()
		state.Path = plan.Path
		setFileState(ctx, &resp.State, resp.Identity, state, moved, have, &resp.Diagnostics)

		p = plan.Path.ValueString()
	}

	if contentUnchanged(plan, state) {
		// Nothing for DSM to store, as when only create_parents changed.
		e, found, err := dsmfilestation.Stat(ctx, c, p)
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM file before update", err)
			return
		}

		if !found || e.IsDir {
			resp.Diagnostics.AddError("File is missing on DSM", fmt.Sprintf("DSM has no file at %q. Refresh to see what Terraform plans next.", p))
			return
		}

		have, _ := plan.stateBytes()
		m := fileState(plan, e, have)
		m.ID, m.RealPath, m.Size, m.CreatedTime = planned(plan.ID, m.ID), planned(plan.RealPath, m.RealPath), planned(plan.Size, m.Size), planned(plan.CreatedTime, m.CreatedTime)
		writeFileState(ctx, &resp.State, resp.Identity, m, &resp.Diagnostics)

		return
	}

	if e := rewriteFile(ctx, c, p, content, &resp.Diagnostics); e != nil {
		setFileState(ctx, &resp.State, resp.Identity, plan, *e, content, &resp.Diagnostics)
	}
}

// contentUnchanged reports whether plan asks for the content state has.
func contentUnchanged(plan, state fileStationFileResourceModel) bool {
	return plan.Content.Equal(state.Content) && plan.ContentBase64.Equal(state.ContentBase64) &&
		plan.ContentWOVersion.Equal(state.ContentWOVersion) && plan.plain() == state.plain()
}

// sameFile recognises the file at a new path after a move made outside this
// resource: by content when state has it (and half way through a move, by
// creation time too), otherwise by creation time.
func (r *fileStationFileResource) sameFile(c *client.Client, state fileStationFileResourceModel) sameObject {
	_, leaf := dsmfilestation.Split(state.Path.ValueString())
	byTime := sameCrtime(c, state.CreatedTime, leaf)

	have, ok := state.stateBytes()
	if !ok {
		return byTime
	}

	return sameContent(func(ctx context.Context, e dsmfilestation.Entry, _ place) (bool, error) {
		return fileHolds(ctx, c, e, have)
	}, byTime)
}

func (r *fileStationFileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fileStationFileResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deleteFile(ctx, r.data, state.Path.ValueString(), state.CreatedTime, &resp.Diagnostics)
}

func (r *fileStationFileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importPath(ctx, req, resp)
}

// setFileState writes state and identity: the configured content (never the
// write-only forms), the observed path, size and creation time, and the MD5
// of content, which is nil for write-only content.
func setFileState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m fileStationFileResourceModel, e dsmfilestation.Entry, content []byte, diags *diag.Diagnostics) {
	writeFileState(ctx, state, identity, fileState(m, e, content), diags)
}

func writeFileState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m fileStationFileResourceModel, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, pathIdentityModel{Path: m.Path})...)
	}
}

// fileState is the file e as DSM shows it, with content's digest and the
// attributes Terraform tracks itself taken from m.
func fileState(m fileStationFileResourceModel, e dsmfilestation.Entry, content []byte) fileStationFileResourceModel {
	digest := types.StringNull()
	if m.plain() || (m.ContentWOVersion.IsNull() && content != nil) {
		digest = types.StringValue(md5Hex(content))
	}

	return fileStationFileResourceModel{
		ID:               types.StringValue(e.Path),
		Path:             types.StringValue(e.Path),
		Content:          m.Content,
		ContentBase64:    m.ContentBase64,
		ContentWO:        types.StringNull(),
		ContentBase64WO:  types.StringNull(),
		ContentWOVersion: m.ContentWOVersion,
		CreateParents:    m.CreateParents,
		RealPath:         types.StringValue(e.RealPath),
		Size:             sizeValue(e),
		MD5:              digest,
		CreatedTime:      timeValue(e.CrTime),
	}
}

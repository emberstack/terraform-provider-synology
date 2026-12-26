package universalsearch

import (
	"context"
	"fmt"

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
	dsmuniversalsearch "github.com/emberstack/terraform-provider-synology/internal/dsm/universalsearch"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const folderKind = "Universal Search folder"

var (
	_ resource.ResourceWithConfigure      = (*universalSearchFolderResource)(nil)
	_ resource.ResourceWithIdentity       = (*universalSearchFolderResource)(nil)
	_ resource.ResourceWithImportState    = (*universalSearchFolderResource)(nil)
	_ resource.ResourceWithValidateConfig = (*universalSearchFolderResource)(nil)
)

// NewUniversalSearchFolderResource returns the
// synology_universal_search_folder resource.
func NewUniversalSearchFolderResource() resource.Resource {
	return &universalSearchFolderResource{}
}

type universalSearchFolderResource struct {
	data *kit.ProviderData
}

type folderModel struct {
	Path     types.String `tfsdk:"path"`
	Name     types.String `tfsdk:"name"`
	Document types.Bool   `tfsdk:"document"`
	Audio    types.Bool   `tfsdk:"audio"`
	Video    types.Bool   `tfsdk:"video"`
	Photo    types.Bool   `tfsdk:"photo"`
}

type folderIdentityModel struct {
	Path types.String `tfsdk:"path"`
}

func (r *universalSearchFolderResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_universal_search_folder"
}

func (r *universalSearchFolderResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	flag := func(what string) schema.BoolAttribute {
		return schema.BoolAttribute{
			Description: "Whether Universal Search indexes the content of " + what + ", not only their names. Defaults to false.",
			Optional:    true, Computed: true, Default: booldefault.StaticBool(false),
		}
	}

	resp.Schema = schema.Schema{
		Description: "A folder Universal Search indexes (Universal Search > Settings > Indexed Folder List). DSM indexes every file's " +
			"name and properties, and the content of the kinds of file switched on here. Creating an entry for a folder DSM already " +
			"indexes is refused: import it instead, by its path. Destroying it stops indexing and leaves the files. " +
			"It needs the Universal Search package.",
		Attributes: map[string]schema.Attribute{
			"path": schema.StringAttribute{
				Description:   "The folder, as a path from its shared folder, such as `/docs/manuals`. Changing it replaces the entry.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name":     schema.StringAttribute{Description: "The name Universal Search shows for the folder.", Required: true},
			"document": flag("documents"),
			"audio":    flag("audio files"),
			"video":    flag("videos"),
			"photo":    flag("photos"),
		},
	}
}

func (r *universalSearchFolderResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"path": identityschema.StringAttribute{Description: "The folder's path.", RequiredForImport: true},
		},
	}
}

func (r *universalSearchFolderResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *universalSearchFolderResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var p types.String

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("path"), &p)...)

	if kit.Known(p) {
		if why := client.CheckNASPath(p.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid path", fmt.Sprintf("%q %s.", p.ValueString(), why))
		}
	}
}

func specOf(m folderModel) dsmuniversalsearch.FolderSpec {
	return dsmuniversalsearch.FolderSpec{
		Path: m.Path.ValueString(), Name: m.Name.ValueString(),
		Document: m.Document.ValueBool(), Audio: m.Audio.ValueBool(), Video: m.Video.ValueBool(), Photo: m.Photo.ValueBool(),
	}
}

func folderShows(f dsmuniversalsearch.Folder, s dsmuniversalsearch.FolderSpec) bool {
	eq := func(p *bool, v bool) bool { return p != nil && *p == v }

	return f.Name != nil && *f.Name == s.Name && eq(f.Document, s.Document) && eq(f.Audio, s.Audio) && eq(f.Video, s.Video) && eq(f.Photo, s.Photo)
}

func setFolderState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, f dsmuniversalsearch.Folder, diags *diag.Diagnostics) {
	m := folderModel{
		Path: types.StringValue(f.Path), Name: types.StringPointerValue(f.Name),
		Document: types.BoolPointerValue(f.Document), Audio: types.BoolPointerValue(f.Audio),
		Video: types.BoolPointerValue(f.Video), Photo: types.BoolPointerValue(f.Photo),
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, folderIdentityModel{Path: m.Path})...)
	}
}

func (r *universalSearchFolderResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan folderModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	s := specOf(plan)

	_, found, err := dsmuniversalsearch.FindFolder(ctx, c, s.Path)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+folderKind+"s before create", err)
		return
	}

	exists := func() {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "DSM "+folderKind+" already exists",
			fmt.Sprintf("Universal Search already indexes %q. Import it with an import block instead of creating it.", s.Path))
	}

	if found {
		exists()
		return
	}

	writeErr := dsmuniversalsearch.AddFolder(ctx, c, s)

	switch {
	case client.ErrorCode(writeErr) == dsmuniversalsearch.CodeFolderExists:
		exists()
		return
	case writeErr != nil && !client.OutcomeUnknown(writeErr):
		kit.AddError(&resp.Diagnostics, "Creating DSM "+folderKind, writeErr)
		return
	}

	var created *dsmuniversalsearch.Folder

	_, readErr := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		f, found, err := dsmuniversalsearch.FindFolder(ctx, c, s.Path)
		if found {
			created = &f
		}

		return found, err
	})

	switch {
	case created == nil && writeErr != nil:
		kit.AddError(&resp.Diagnostics, "Creating DSM "+folderKind, writeErr)
	case created == nil && readErr != nil:
		kit.CreatedUnread(&resp.Diagnostics, folderKind, s.Path, readErr)
	case created == nil:
		resp.Diagnostics.AddError("DSM accepted the change, but did not show it",
			fmt.Sprintf("DSM acknowledged indexing %q, but does not list it. Nothing was saved to state.", s.Path))
	default:
		setFolderState(ctx, &resp.State, resp.Identity, *created, &resp.Diagnostics)

		switch {
		case writeErr != nil:
			kit.LostReply(&resp.Diagnostics, folderKind, s.Path, false)
		case !folderShows(*created, s):
			kit.NotStored(&resp.Diagnostics, folderKind, "name or file kinds", false)
		}
	}
}

func (r *universalSearchFolderResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var p types.String

	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("path"), &p)...)
	if resp.Diagnostics.HasError() {
		return
	}

	f, found, err := dsmuniversalsearch.FindFolder(ctx, r.data.Client, p.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+folderKind, err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	setFolderState(ctx, &resp.State, resp.Identity, f, &resp.Diagnostics)
}

func (r *universalSearchFolderResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan folderModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	s := specOf(plan)

	current, found, err := dsmuniversalsearch.FindFolder(ctx, c, s.Path)
	if err != nil || !found {
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM "+folderKind+" before update", err)
		} else {
			resp.Diagnostics.AddError("DSM "+folderKind+" is gone", fmt.Sprintf("Universal Search no longer indexes %q. Refresh to plan adding it again.", s.Path))
		}

		return
	}

	var last *dsmuniversalsearch.Folder

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM " + folderKind,
		Err:     dsmuniversalsearch.SetFolder(ctx, c, s, current),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			f, found, err := dsmuniversalsearch.FindFolder(ctx, c, s.Path)
			if err != nil || !found {
				return false, err
			}

			last = &f

			return folderShows(f, s), nil
		},
		NotStored: "DSM acknowledged the change to the indexed folder, but did not show it within the time allowed. State keeps what DSM shows.",
	})

	if last != nil {
		setFolderState(ctx, &resp.State, resp.Identity, *last, &resp.Diagnostics)
	}
}

func (r *universalSearchFolderResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var p types.String

	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("path"), &p)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	folder := p.ValueString()

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary:     "Deleting DSM " + folderKind,
		Err:         dsmuniversalsearch.DeleteFolders(ctx, c, folder),
		Budget:      r.data.Budget(readBackBudget),
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmuniversalsearch.CodeFolderNotIndexed },
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmuniversalsearch.FindFolder(ctx, c, folder)
			return !found, err
		},
		NotStored: "DSM acknowledged no longer indexing the folder, but still lists it.",
	})
}

func (r *universalSearchFolderResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID

	if id == "" && req.Identity != nil {
		var identity folderIdentityModel

		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}

		id = identity.Path.ValueString()
	}

	if why := client.CheckNASPath(id); why != "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Import an indexed folder by its path, such as /docs/manuals; %q %s.", id, why))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("path"), types.StringValue(id))...)

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, folderIdentityModel{Path: types.StringValue(id)})...)
	}
}

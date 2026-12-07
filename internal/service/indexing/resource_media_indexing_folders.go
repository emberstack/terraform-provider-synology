package indexing

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmindexing "github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const (
	foldersGroup = "media_indexing_folders"
	foldersKind  = "indexed media folders"
)

var (
	_ resource.ResourceWithConfigure      = (*foldersResource)(nil)
	_ resource.ResourceWithIdentity       = (*foldersResource)(nil)
	_ resource.ResourceWithImportState    = (*foldersResource)(nil)
	_ resource.ResourceWithValidateConfig = (*foldersResource)(nil)
)

// NewMediaIndexingFoldersResource returns the
// synology_media_indexing_folders resource.
func NewMediaIndexingFoldersResource() resource.Resource {
	return &foldersResource{}
}

type foldersResource struct {
	data *kit.ProviderData
}

type foldersModel struct {
	ID      types.String  `tfsdk:"id"`
	Folders []folderModel `tfsdk:"folders"`
}

type folderModel struct {
	Path  types.String `tfsdk:"path"`
	Name  types.String `tfsdk:"name"`
	Photo types.Bool   `tfsdk:"photo"`
	Music types.Bool   `tfsdk:"music"`
	Video types.Bool   `tfsdk:"video"`
}

func (r *foldersResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_media_indexing_folders"
}

func (r *foldersResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	flag := func(what string) schema.BoolAttribute {
		return schema.BoolAttribute{Description: "Whether DSM indexes " + what + " in the folder.", Required: true}
	}

	resp.Schema = schema.Schema{
		Description: "The media folders the Indexing Service indexes for photo, music and video apps (Control Panel > Indexing Service > " +
			"Indexed Folder). Authoritative: a folder the configuration does not list is no longer indexed, except the default folders " +
			"DSM and packages index by themselves, which are kept as DSM lists them; listing one is refused. Creating the resource while DSM indexes folders the " +
			"configuration does not list is refused, because the plan could not show their removal: import it instead. An apply that " +
			"finds the folders changed in DSM since the plan stops. Import with the ID `" + foldersGroup + "`. Destroying the resource " +
			"leaves the folders indexed.",
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(foldersGroup),
			"folders": schema.SetNestedAttribute{
				Description: "The indexed folders, default folders left out.",
				Required:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"path":  schema.StringAttribute{Description: "The folder, as a path from its shared folder, such as `/photo/2026`.", Required: true},
						"name":  schema.StringAttribute{Description: "The name DSM shows for the folder.", Required: true},
						"photo": flag("photos"),
						"music": flag("music"),
						"video": flag("videos"),
					},
				},
			},
		},
	}
}

func (r *foldersResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(foldersGroup)
}

func (r *foldersResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *foldersResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config foldersModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	seen := map[string]bool{}

	for _, f := range config.Folders {
		if f.Path.IsUnknown() || f.Path.IsNull() {
			continue
		}

		p := f.Path.ValueString()
		if why := client.CheckNASPath(p); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("folders"), "Invalid path", fmt.Sprintf("%q %s.", p, why))
		}

		if seen[p] {
			resp.Diagnostics.AddAttributeError(path.Root("folders"), "Duplicate folder", fmt.Sprintf("%q is listed twice.", p))
		}

		seen[p] = true
	}
}

// own is DSM's list without the default folders, sorted by path.
func own(folders []dsmindexing.Folder) []dsmindexing.Folder {
	out := slices.DeleteFunc(slices.Clone(folders), func(f dsmindexing.Folder) bool { return f.Default })
	slices.SortFunc(out, func(a, b dsmindexing.Folder) int { return strings.Compare(a.Path, b.Path) })

	return out
}

func toFolders(models []folderModel) []dsmindexing.Folder {
	out := make([]dsmindexing.Folder, 0, len(models))

	for _, m := range models {
		f := dsmindexing.Folder{Path: m.Path.ValueString(), Name: m.Name.ValueString(), Types: []string{}}

		if m.Music.ValueBool() {
			f.Types = append(f.Types, dsmindexing.TypeMusic)
		}

		if m.Photo.ValueBool() {
			f.Types = append(f.Types, dsmindexing.TypePhoto)
		}

		if m.Video.ValueBool() {
			f.Types = append(f.Types, dsmindexing.TypeVideo)
		}

		out = append(out, f)
	}

	slices.SortFunc(out, func(a, b dsmindexing.Folder) int { return strings.Compare(a.Path, b.Path) })

	return out
}

func toModels(folders []dsmindexing.Folder) []folderModel {
	out := make([]folderModel, 0, len(folders))
	for _, f := range folders {
		out = append(out, folderModel{
			Path: types.StringValue(f.Path), Name: types.StringValue(f.Name),
			Photo: types.BoolValue(slices.Contains(f.Types, dsmindexing.TypePhoto)),
			Music: types.BoolValue(slices.Contains(f.Types, dsmindexing.TypeMusic)),
			Video: types.BoolValue(slices.Contains(f.Types, dsmindexing.TypeVideo)),
		})
	}

	return out
}

// same reports whether two lists of non-default folders are equal.
func same(a, b []dsmindexing.Folder) bool {
	return slices.EqualFunc(a, b, func(x, y dsmindexing.Folder) bool {
		return x.Path == y.Path && x.Name == y.Name && slices.Equal(x.Types, y.Types)
	})
}

func paths(folders []dsmindexing.Folder) string {
	out := make([]string, 0, len(folders))
	for _, f := range folders {
		out = append(out, f.Path)
	}

	return strings.Join(out, ", ")
}

func (r *foldersResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, folders []dsmindexing.Folder) error {
	if diags := state.Set(ctx, foldersModel{ID: types.StringValue(foldersGroup), Folders: toModels(own(folders))}); diags.HasError() {
		return kit.Problemf("the folders cannot be stored")
	}

	var diags diag.Diagnostics
	kit.SetSettingsIdentity(ctx, identity, foldersGroup, &diags)

	if diags.HasError() {
		return kit.Problemf("the identity cannot be stored")
	}

	return nil
}

// apply writes want, keeping DSM's default folders. prior is the state's
// folders before an update, or nil on create.
func (r *foldersResource) apply(ctx context.Context, want []dsmindexing.Folder, prior []dsmindexing.Folder, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	current, err := dsmindexing.GetFolders(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM "+foldersKind, err)
		return
	}

	mine := own(current)

	// DSM's default folders stay as DSM lists them, and are sent as they are:
	// listed in the configuration too, one would be sent twice.
	for _, w := range want {
		if slices.ContainsFunc(current, func(f dsmindexing.Folder) bool { return f.Default && f.Path == w.Path }) {
			diags.AddAttributeError(path.Root("folders"), "Default folder listed",
				fmt.Sprintf("DSM indexes %q as a default folder, which it keeps by itself and the resource leaves as it is. Leave it out of folders.", w.Path))

			return
		}
	}

	if prior == nil {
		var dropped []dsmindexing.Folder

		for _, f := range mine {
			if !slices.ContainsFunc(want, func(w dsmindexing.Folder) bool { return w.Path == f.Path }) {
				dropped = append(dropped, f)
			}
		}

		if len(dropped) > 0 {
			diags.AddAttributeError(path.Root("folders"), "DSM indexes folders the configuration does not list",
				fmt.Sprintf("DSM indexes %s, which this configuration would stop indexing. Add them to folders, or import the resource "+
					"(ID %q) to see the change as a plan first.", paths(dropped), foldersGroup))

			return
		}
	} else if !same(mine, prior) {
		diags.AddError("Indexed folders changed after the plan",
			"DSM's indexed folders differ from the ones the plan was made against, so the apply stops instead of overwriting changes nobody reviewed. "+
				"Run terraform plan again.")

		return
	}

	if same(mine, want) {
		if err := r.setState(ctx, state, identity, current); err != nil {
			kit.AddError(diags, "Saving DSM "+foldersKind, err)
		}

		return
	}

	write := slices.DeleteFunc(slices.Clone(current), func(f dsmindexing.Folder) bool { return !f.Default })
	write = append(write, want...)

	last := current

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Writing DSM " + foldersKind,
		Err:     dsmindexing.SetFolders(ctx, c, write),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			got, err := dsmindexing.GetFolders(ctx, c)
			if err != nil {
				return false, err
			}

			last = got

			return same(own(got), want), nil
		},
		NotStored: "DSM acknowledged the indexed folders, but did not show them within the time allowed. State holds what DSM shows.",
	})

	if err := r.setState(ctx, state, identity, last); err != nil {
		kit.AddError(diags, "Saving DSM "+foldersKind, err)
	}
}

func (r *foldersResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan foldersModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, toFolders(plan.Folders), nil, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *foldersResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	folders, err := dsmindexing.GetFolders(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+foldersKind, err)
		return
	}

	if err := r.setState(ctx, &resp.State, resp.Identity, folders); err != nil {
		kit.AddError(&resp.Diagnostics, "Saving DSM "+foldersKind, err)
	}
}

func (r *foldersResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state foldersModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, toFolders(plan.Folders), toFolders(state.Folders), &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete forgets the folders; DSM keeps indexing them.
func (r *foldersResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *foldersResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, foldersGroup, req, resp)
}

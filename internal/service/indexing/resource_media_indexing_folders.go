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
	_ resource.ResourceWithConfigure      = (*mediaIndexingFoldersResource)(nil)
	_ resource.ResourceWithIdentity       = (*mediaIndexingFoldersResource)(nil)
	_ resource.ResourceWithImportState    = (*mediaIndexingFoldersResource)(nil)
	_ resource.ResourceWithValidateConfig = (*mediaIndexingFoldersResource)(nil)
)

// NewMediaIndexingFoldersResource returns the
// synology_media_indexing_folders resource.
func NewMediaIndexingFoldersResource() resource.Resource {
	return &mediaIndexingFoldersResource{}
}

type mediaIndexingFoldersResource struct {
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

func (r *mediaIndexingFoldersResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_media_indexing_folders"
}

func (r *mediaIndexingFoldersResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	flag := func(what string) schema.BoolAttribute {
		return schema.BoolAttribute{Description: "Whether DSM indexes " + what + " in the folder.", Required: true}
	}

	resp.Schema = schema.Schema{
		Description: "The media folders the Indexing Service indexes for photo, music and video apps (Control Panel > Indexing Service > " +
			"Indexed Folder). Authoritative: a folder the configuration does not list is no longer indexed, except the default folders " +
			"DSM and packages index by themselves. Those are kept as DSM lists them and not shown, unless the configuration lists one: " +
			"then its name and media types are managed too, until it is left out again. Creating the resource while DSM indexes other folders the " +
			"configuration does not list is refused, because the plan could not show their removal: import it instead. An apply that " +
			"finds the folders changed in DSM since the plan stops. Import with the ID `" + foldersGroup + "`. Destroying the resource " +
			"leaves the folders indexed.",
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(foldersGroup),
			"folders": schema.SetNestedAttribute{
				Description: "The indexed folders. A default folder of DSM or a package may be listed or left out.",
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

func (r *mediaIndexingFoldersResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(foldersGroup)
}

func (r *mediaIndexingFoldersResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *mediaIndexingFoldersResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var folders types.Set

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("folders"), &folders)...)

	// Elements is empty for a set that is null or not known yet.
	seen := map[string]bool{}

	for _, element := range folders.Elements() {
		folder, ok := element.(types.Object)
		if !ok {
			continue
		}

		// An element not known yet has no attributes.
		value, ok := folder.Attributes()["path"].(types.String)
		if !ok || value.IsUnknown() || value.IsNull() {
			continue
		}

		p := value.ValueString()
		if why := client.CheckNASPath(p); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("folders"), "Invalid path", fmt.Sprintf("%q %s.", p, why))
		}

		if seen[p] {
			resp.Diagnostics.AddAttributeError(path.Root("folders"), "Duplicate folder", fmt.Sprintf("%q is listed twice.", p))
		}

		seen[p] = true
	}
}

// managed is the part of DSM's list the resource shows, sorted by path: every
// folder but the default ones that listed, the folders of the configuration
// or of the prior state, leaves out.
func managed(folders, listed []dsmindexing.Folder) []dsmindexing.Folder {
	out := slices.DeleteFunc(slices.Clone(folders), func(f dsmindexing.Folder) bool { return f.Default && !lists(listed, f.Path) })
	slices.SortFunc(out, func(a, b dsmindexing.Folder) int { return strings.Compare(a.Path, b.Path) })

	return out
}

func lists(folders []dsmindexing.Folder, p string) bool {
	return slices.ContainsFunc(folders, func(f dsmindexing.Folder) bool { return f.Path == p })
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

// sameFolders reports whether two sorted lists hold the same folders, whether
// DSM lists them as default ones or not.
func sameFolders(a, b []dsmindexing.Folder) bool {
	return slices.EqualFunc(a, b, func(x, y dsmindexing.Folder) bool {
		return x.Path == y.Path && x.Name == y.Name && slices.Equal(x.Types, y.Types)
	})
}

func joinPaths(folders []dsmindexing.Folder) string {
	out := make([]string, 0, len(folders))
	for _, f := range folders {
		out = append(out, f.Path)
	}

	return strings.Join(out, ", ")
}

// setState stores the part of folders, DSM's list, that managed shows for
// listed.
func (r *mediaIndexingFoldersResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, folders, listed []dsmindexing.Folder, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, foldersModel{ID: types.StringValue(foldersGroup), Folders: toModels(managed(folders, listed))})...)
	kit.SetSettingsIdentity(ctx, identity, foldersGroup, diags)
}

// apply makes DSM, which has current, index want and its own default folders. A
// write that current is too incomplete to build is refused, and state is left
// as it was.
func (r *mediaIndexingFoldersResource) apply(ctx context.Context, current, want []dsmindexing.Folder, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	if sameFolders(managed(current, want), want) {
		r.setState(ctx, state, identity, current, want, diags)
		return
	}

	if err := dsmindexing.CheckFolders(current); err != nil {
		kit.AddError(diags, "Writing DSM "+foldersKind, err)
		return
	}

	c, last := r.data.Client, current

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Writing DSM " + foldersKind,
		Err:     dsmindexing.SetFolders(ctx, c, merge(current, want)),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			got, err := dsmindexing.GetFolders(ctx, c)
			if err != nil {
				return false, err
			}

			last = got

			return sameFolders(managed(got, want), want), nil
		},
		NotStored: "DSM acknowledged the indexed folders, but did not show them within the time allowed. State holds what DSM shows.",
	})

	r.setState(ctx, state, identity, last, want, diags)
}

// merge is the list to write: DSM's default folders, each as want has it when
// want lists it, and the rest of want. A folder stays a default one.
func merge(current, want []dsmindexing.Folder) []dsmindexing.Folder {
	list := []dsmindexing.Folder{}

	for _, f := range current {
		if !f.Default {
			continue
		}

		if i := slices.IndexFunc(want, func(w dsmindexing.Folder) bool { return w.Path == f.Path }); i >= 0 {
			f.Name, f.Types = want[i].Name, want[i].Types
		}

		list = append(list, f)
	}

	for _, w := range want {
		if !lists(list, w.Path) {
			list = append(list, w)
		}
	}

	return list
}

func (r *mediaIndexingFoldersResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan foldersModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	want := toFolders(plan.Folders)

	current, err := dsmindexing.GetFolders(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+foldersKind, err)
		return
	}

	dropped := slices.DeleteFunc(managed(current, nil), func(f dsmindexing.Folder) bool { return lists(want, f.Path) })
	if len(dropped) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("folders"), "DSM indexes folders the configuration does not list",
			fmt.Sprintf("DSM indexes %s, which this configuration would stop indexing. Add them to folders, or import the resource "+
				"(ID %q) to see the change as a plan first.", joinPaths(dropped), foldersGroup))

		return
	}

	r.apply(ctx, current, want, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *mediaIndexingFoldersResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	// After an import the prior state lists no folder.
	var prior foldersModel

	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	folders, err := dsmindexing.GetFolders(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+foldersKind, err)
		return
	}

	r.setState(ctx, &resp.State, resp.Identity, folders, toFolders(prior.Folders), &resp.Diagnostics)
}

func (r *mediaIndexingFoldersResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state foldersModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	if resp.Diagnostics.HasError() {
		return
	}

	current, err := dsmindexing.GetFolders(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+foldersKind, err)
		return
	}

	prior := toFolders(state.Folders)
	if !sameFolders(managed(current, prior), prior) {
		resp.Diagnostics.AddError("Indexed folders changed after the plan",
			"DSM's indexed folders differ from the ones the plan was made against, so the apply stops instead of overwriting changes nobody reviewed. "+
				"Run terraform plan again.")

		return
	}

	r.apply(ctx, current, toFolders(plan.Folders), &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete forgets the folders; DSM keeps indexing them.
func (r *mediaIndexingFoldersResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *mediaIndexingFoldersResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, foldersGroup, req, resp)
}

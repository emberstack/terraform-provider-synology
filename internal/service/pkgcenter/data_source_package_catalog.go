package pkgcenter

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*packageCatalogDataSource)(nil)

// NewPackageCatalogDataSource returns the synology_package_catalog data
// source.
func NewPackageCatalogDataSource() datasource.DataSource {
	return &packageCatalogDataSource{}
}

type packageCatalogDataSource struct {
	data *kit.ProviderData
}

type packageCatalogModel struct {
	Beta     types.Bool         `tfsdk:"beta"`
	Packages []catalogItemModel `tfsdk:"packages"`
}

type catalogItemModel struct {
	Name          types.String `tfsdk:"name"`
	DisplayName   types.String `tfsdk:"display_name"`
	Version       types.String `tfsdk:"version"`
	Beta          types.Bool   `tfsdk:"beta"`
	Size          types.Int64  `tfsdk:"size"`
	QuickInstall  types.Bool   `tfsdk:"quick_install"`
	Paid          types.Bool   `tfsdk:"paid"`
	InstallType   types.String `tfsdk:"install_type"`
	DependsOn     types.List   `tfsdk:"depends_on"`
	ConflictsWith types.List   `tfsdk:"conflicts_with"`
}

func (d *packageCatalogDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_package_catalog"
}

func (d *packageCatalogDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the packages Synology's catalogue offers this DSM, as Package Center > All Packages shows them. DSM fetches " +
			"the catalogue from Synology, so it needs Internet access.",
		Attributes: map[string]schema.Attribute{
			"beta": schema.BoolAttribute{
				Description: "List the beta catalogue instead of the stable one. Defaults to false.",
				Optional:    true,
			},
			"packages": schema.ListNestedAttribute{
				Description: "Catalogue packages, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":         schema.StringAttribute{Description: "The package's id, the `name` of a `synology_package`.", Computed: true},
						"display_name": schema.StringAttribute{Description: "The package's name as Package Center shows it; empty when the catalogue gives none.", Computed: true},
						"version":      schema.StringAttribute{Description: "The version the catalogue offers.", Computed: true},
						"beta":         schema.BoolAttribute{Description: "Whether the version is a beta.", Computed: true},
						"size":         schema.Int64Attribute{Description: "The package file's size, in bytes; null when the catalogue gives none.", Computed: true},
						"quick_install": schema.BoolAttribute{
							Description: "Whether DSM installs the package without its installation wizard; `synology_package` installs only those.",
							Computed:    true,
						},
						"paid": schema.BoolAttribute{
							Description: "Whether the package must be bought. The catalogue does not say so outright: the provider takes a `type` other than 0 " +
								"for a package that must be bought. `synology_package` installs only the others.",
							Computed: true,
						},
						"install_type": schema.StringAttribute{
							Description: "`system` for a package DSM itself depends on; null when the catalogue gives none.",
							Computed:    true,
						},
						"depends_on": schema.ListAttribute{
							Description: "The packages it needs installed, sorted.",
							ElementType: types.StringType,
							Computed:    true,
						},
						"conflicts_with": schema.ListAttribute{
							Description: "The packages it cannot be installed next to, sorted.",
							ElementType: types.StringType,
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (d *packageCatalogDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *packageCatalogDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config packageCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	entries, err := dsmpkgcenter.Catalog(ctx, d.data.Client, config.Beta.ValueBool())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Package Center's catalogue", err)
		return
	}

	state := packageCatalogModel{Beta: config.Beta, Packages: make([]catalogItemModel, 0, len(entries))}

	for _, e := range entries {
		deps, diags := types.ListValueFrom(ctx, types.StringType, e.DependsOn)
		resp.Diagnostics.Append(diags...)

		conflicts, diags := types.ListValueFrom(ctx, types.StringType, e.ConflictsWith)
		resp.Diagnostics.Append(diags...)

		state.Packages = append(state.Packages, catalogItemModel{
			Name:          types.StringValue(e.ID),
			DisplayName:   types.StringValue(e.DisplayName),
			Version:       types.StringValue(e.Version),
			Beta:          types.BoolValue(e.Beta),
			Size:          types.Int64PointerValue(e.Size),
			QuickInstall:  types.BoolValue(e.QuickInstall),
			Paid:          types.BoolValue(e.Paid),
			InstallType:   types.StringPointerValue(e.InstallType),
			DependsOn:     deps,
			ConflictsWith: conflicts,
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

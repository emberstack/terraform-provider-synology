package pkgcenter

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*packagesDataSource)(nil)

// NewPackagesDataSource returns the synology_packages data source.
func NewPackagesDataSource() datasource.DataSource {
	return &packagesDataSource{}
}

type packagesDataSource struct {
	data *kit.ProviderData
}

type packagesDataSourceModel struct {
	Packages []packagesItemModel `tfsdk:"packages"`
}

type packagesItemModel struct {
	Name                types.String `tfsdk:"name"`
	DisplayName         types.String `tfsdk:"display_name"`
	Version             types.String `tfsdk:"version"`
	Status              types.String `tfsdk:"status"`
	Running             types.Bool   `tfsdk:"running"`
	Startable           types.Bool   `tfsdk:"startable"`
	InstallType         types.String `tfsdk:"install_type"`
	Volume              types.String `tfsdk:"volume"`
	Beta                types.Bool   `tfsdk:"beta"`
	CanUninstall        types.Bool   `tfsdk:"can_uninstall"`
	AutoUpdate          types.Bool   `tfsdk:"auto_update"`
	AutoUpdateImportant types.Bool   `tfsdk:"auto_update_important"`
	DSMApps             types.List   `tfsdk:"dsm_apps"`
}

func (d *packagesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_packages"
}

func (d *packagesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every package installed on DSM, as Package Center > Installed shows them, system packages included. A field " +
			"DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"packages": schema.ListNestedAttribute{
				Description: "Installed packages, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":         schema.StringAttribute{Description: "The package's id in Package Center, such as `PDFViewer`.", Computed: true},
						"display_name": schema.StringAttribute{Description: "The package's name as Package Center shows it, such as `PDF Viewer`.", Computed: true},
						"version":      schema.StringAttribute{Description: "The installed version.", Computed: true},
						"status": schema.StringAttribute{
							Description: "DSM's status of the package, such as `running`, `stop`, `installing` or `broken`.",
							Computed:    true,
						},
						"running":      schema.BoolAttribute{Description: "Whether DSM reports the package running.", Computed: true},
						"startable":    schema.BoolAttribute{Description: "Whether the package can be started and stopped.", Computed: true},
						"install_type": schema.StringAttribute{Description: "`system` for a package DSM itself depends on, empty otherwise.", Computed: true},
						"volume": schema.StringAttribute{
							Description: "The volume the package is installed on, such as `/volume1`; null for a package installed with DSM.",
							Computed:    true,
						},
						"beta":          schema.BoolAttribute{Description: "Whether the installed version is a beta.", Computed: true},
						"can_uninstall": schema.BoolAttribute{Description: "Whether Package Center offers to uninstall the package.", Computed: true},
						"auto_update":   schema.BoolAttribute{Description: "Whether DSM updates the package automatically.", Computed: true},
						"auto_update_important": schema.BoolAttribute{
							Description: "Whether DSM installs the package's important updates automatically.",
							Computed:    true,
						},
						"dsm_apps": schema.ListAttribute{
							Description: "The package's desktop applications, as DSM names them.",
							ElementType: types.StringType,
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (d *packagesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *packagesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	packages, err := dsmpkgcenter.List(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM packages", err)
		return
	}

	state := packagesDataSourceModel{Packages: make([]packagesItemModel, 0, len(packages))}

	for _, p := range packages {
		apps, diags := types.ListValueFrom(ctx, types.StringType, nonNil(p.Apps()))
		resp.Diagnostics.Append(diags...)

		item := packagesItemModel{
			Name:                types.StringValue(p.ID),
			DisplayName:         types.StringValue(p.Name),
			Version:             types.StringValue(p.Version),
			Status:              types.StringPointerValue(p.Status),
			Running:             types.BoolValue(p.Running()),
			Startable:           types.BoolPointerValue(p.Startable),
			InstallType:         types.StringPointerValue(p.InstallType),
			Volume:              types.StringNull(),
			Beta:                types.BoolPointerValue(p.Beta),
			CanUninstall:        types.BoolPointerValue(p.CanUninstall),
			AutoUpdate:          types.BoolPointerValue(p.AutoUpdate),
			AutoUpdateImportant: types.BoolPointerValue(p.AutoUpdateImportant),
			DSMApps:             apps,
		}

		if v := p.Volume(); v != "" {
			item.Volume = types.StringValue(v)
		}

		state.Packages = append(state.Packages, item)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

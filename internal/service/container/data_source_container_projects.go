package container

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*containerProjectsDataSource)(nil)

// NewContainerProjectsDataSource returns the synology_container_projects data
// source.
func NewContainerProjectsDataSource() datasource.DataSource {
	return &containerProjectsDataSource{}
}

type containerProjectsDataSource struct {
	data *kit.ProviderData
}

type containerProjectsDataSourceModel struct {
	Projects []containerProjectsItemModel `tfsdk:"projects"`
}

type containerProjectsItemModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Path      types.String `tfsdk:"path"`
	RealPath  types.String `tfsdk:"real_path"`
	Status    types.String `tfsdk:"status"`
	IsPackage types.Bool   `tfsdk:"is_package"`
	CreatedAt types.String `tfsdk:"created_at"`
	UpdatedAt types.String `tfsdk:"updated_at"`
}

func (d *containerProjectsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_projects"
}

func (d *containerProjectsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every Container Manager project. Compose content, which often carries secrets, is left out. A field DSM does " +
			"not return is null.",
		Attributes: map[string]schema.Attribute{
			"projects": schema.ListNestedAttribute{
				Description: "Projects, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":         schema.StringAttribute{Description: "DSM's id for the project, a UUID.", Computed: true},
						"name":       schema.StringAttribute{Description: "Project name.", Computed: true},
						"path":       schema.StringAttribute{Description: "Project folder, starting with its shared folder, such as `/docker/app`.", Computed: true},
						"real_path":  schema.StringAttribute{Description: "Project folder on its volume, such as `/volume1/docker/app`.", Computed: true},
						"status":     schema.StringAttribute{Description: "DSM's status of the project, such as `RUNNING` or `STOPPED`.", Computed: true},
						"is_package": schema.BoolAttribute{Description: "Whether a DSM package made the project.", Computed: true},
						"created_at": schema.StringAttribute{Description: "When the project was created, as DSM reports it (RFC 3339).", Computed: true},
						"updated_at": schema.StringAttribute{Description: "When the project last changed, as DSM reports it (RFC 3339).", Computed: true},
					},
				},
			},
		},
	}
}

func (d *containerProjectsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *containerProjectsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	projects, err := dsmcontainer.List(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container projects", err)
		return
	}

	state := containerProjectsDataSourceModel{Projects: make([]containerProjectsItemModel, 0, len(projects))}
	for _, p := range projects {
		state.Projects = append(state.Projects, containerProjectsItemModel{
			ID:        types.StringValue(p.ID),
			Name:      types.StringValue(p.Name),
			Path:      types.StringPointerValue(p.SharePath),
			RealPath:  types.StringPointerValue(p.RealPath),
			Status:    types.StringPointerValue(p.Status),
			IsPackage: types.BoolPointerValue(p.IsPackage),
			CreatedAt: types.StringPointerValue(p.CreatedAt),
			UpdatedAt: types.StringPointerValue(p.UpdatedAt),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

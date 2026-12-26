package appportal

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*appPortalApplicationsDataSource)(nil)

// NewAppPortalApplicationsDataSource returns the
// synology_appportal_applications data source.
func NewAppPortalApplicationsDataSource() datasource.DataSource {
	return &appPortalApplicationsDataSource{}
}

type appPortalApplicationsDataSource struct {
	data *kit.ProviderData
}

type applicationsModel struct {
	Applications []applicationItemModel `tfsdk:"applications"`
}

type applicationItemModel struct {
	ID                     types.String `tfsdk:"id"`
	DisplayName            types.String `tfsdk:"display_name"`
	Alias                  types.String `tfsdk:"alias"`
	AccessControlProfileID types.String `tfsdk:"access_control_profile_id"`
	DefaultAlias           types.String `tfsdk:"default_alias"`
	DefaultHTTPPort        types.Int64  `tfsdk:"default_http_port"`
	DefaultHTTPSPort       types.Int64  `tfsdk:"default_https_port"`
}

func (d *appPortalApplicationsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_appportal_applications"
}

func (d *appPortalApplicationsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the DSM applications that have a login portal (Control Panel > Login Portal > Applications).",
		Attributes: map[string]schema.Attribute{
			"applications": schema.ListNestedAttribute{
				Description: "Applications, sorted by id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":                        schema.StringAttribute{Description: "DSM's id for the application.", Computed: true},
						"display_name":              schema.StringAttribute{Description: "The application's name.", Computed: true},
						"alias":                     schema.StringAttribute{Description: "The alias DSM serves it at; empty when none.", Computed: true},
						"access_control_profile_id": schema.StringAttribute{Description: "The access control profile it uses, or null.", Computed: true},
						"default_alias":             schema.StringAttribute{Description: "The alias DSM suggests.", Computed: true},
						"default_http_port":         schema.Int64Attribute{Description: "The HTTP port DSM suggests.", Computed: true},
						"default_https_port":        schema.Int64Attribute{Description: "The HTTPS port DSM suggests.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *appPortalApplicationsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *appPortalApplicationsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	apps, err := dsmappportal.Applications(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM applications", err)
		return
	}

	state := applicationsModel{Applications: make([]applicationItemModel, 0, len(apps))}
	for _, a := range apps {
		state.Applications = append(state.Applications, applicationItemModel{
			ID:                     types.StringValue(a.ID),
			DisplayName:            types.StringValue(a.DisplayName),
			Alias:                  types.StringValue(dsm.Deref(a.Alias)),
			AccessControlProfileID: types.StringPointerValue(a.ProfileID),
			DefaultAlias:           types.StringPointerValue(a.DefaultAlias),
			DefaultHTTPPort:        types.Int64PointerValue(a.DefaultHTTPPort),
			DefaultHTTPSPort:       types.Int64PointerValue(a.DefaultHTTPSPort),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

package appportal

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*appPortalAccessControlProfilesDataSource)(nil)

// NewAppPortalAccessControlProfilesDataSource returns the
// synology_appportal_access_control_profiles data source.
func NewAppPortalAccessControlProfilesDataSource() datasource.DataSource {
	return &appPortalAccessControlProfilesDataSource{}
}

type appPortalAccessControlProfilesDataSource struct {
	data *kit.ProviderData
}

var profileItemTypes = map[string]attr.Type{
	"id":    types.StringType,
	"name":  types.StringType,
	"rules": types.ListType{ElemType: types.ObjectType{AttrTypes: accessTypes}},
}

func (d *appPortalAccessControlProfilesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_appportal_access_control_profiles"
}

func (d *appPortalAccessControlProfilesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every access control profile of DSM's Login Portal.",
		Attributes: map[string]schema.Attribute{
			"profiles": schema.ListNestedAttribute{
				Description: "Profiles, sorted by name, then id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":   schema.StringAttribute{Description: "DSM's UUID for the profile.", Computed: true},
						"name": schema.StringAttribute{Description: "Profile name.", Computed: true},
						"rules": schema.ListNestedAttribute{
							Description: "Rules, in the order DSM applies them.",
							Computed:    true,
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"address": schema.StringAttribute{Description: "IP address or CIDR prefix; null matches every address.", Computed: true},
									"allow":   schema.BoolAttribute{Description: "Whether matching clients are allowed.", Computed: true},
								},
							},
						},
					},
				},
			},
		},
	}
}

func (d *appPortalAccessControlProfilesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *appPortalAccessControlProfilesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	profiles, err := dsmappportal.Profiles(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM access control profiles", err)
		return
	}

	items := make([]attr.Value, 0, len(profiles))

	for _, p := range profiles {
		v, diags := types.ObjectValue(profileItemTypes, map[string]attr.Value{
			"id":    types.StringValue(p.UUID),
			"name":  types.StringValue(p.Name),
			"rules": profileRulesValue(p, &resp.Diagnostics),
		})
		resp.Diagnostics.Append(diags...)
		items = append(items, v)
	}

	list, diags := types.ListValue(types.ObjectType{AttrTypes: profileItemTypes}, items)
	resp.Diagnostics.Append(diags...)

	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("profiles"), list)...)
	}
}

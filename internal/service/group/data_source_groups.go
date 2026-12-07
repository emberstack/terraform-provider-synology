package group

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*groupsDataSource)(nil)

// NewGroupsDataSource returns the synology_groups data source.
func NewGroupsDataSource() datasource.DataSource {
	return &groupsDataSource{}
}

type groupsDataSource struct {
	data *kit.ProviderData
}

type groupsDataSourceModel struct {
	Groups []groupsItemModel `tfsdk:"groups"`
}

type groupsItemModel struct {
	Name        types.String `tfsdk:"name"`
	GID         types.Int64  `tfsdk:"gid"`
	Description types.String `tfsdk:"description"`
}

func (d *groupsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_groups"
}

func (d *groupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every local group. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"groups": schema.ListNestedAttribute{
				Description: "Local groups, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":        schema.StringAttribute{Description: "Group name.", Computed: true},
						"gid":         schema.Int64Attribute{Description: "Group ID.", Computed: true},
						"description": schema.StringAttribute{Description: "Description.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *groupsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *groupsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	groups, err := dsmgroup.List(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM groups", err)
		return
	}

	state := groupsDataSourceModel{Groups: make([]groupsItemModel, 0, len(groups))}
	for _, g := range groups {
		state.Groups = append(state.Groups, groupsItemModel{
			Name:        types.StringPointerValue(g.Name),
			GID:         types.Int64PointerValue(g.GID),
			Description: types.StringPointerValue(g.Description),
		})
	}

	slices.SortFunc(state.Groups, func(a, b groupsItemModel) int { return strings.Compare(a.Name.ValueString(), b.Name.ValueString()) })

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

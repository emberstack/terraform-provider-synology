package group

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*groupDataSource)(nil)

// NewGroupDataSource returns the synology_group data source.
func NewGroupDataSource() datasource.DataSource {
	return &groupDataSource{}
}

type groupDataSource struct {
	data *kit.ProviderData
}

type groupDataSourceModel struct {
	Name        types.String `tfsdk:"name"`
	GID         types.Int64  `tfsdk:"gid"`
	Description types.String `tfsdk:"description"`
	Members     types.Set    `tfsdk:"members"`
}

func (d *groupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (d *groupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads one local group and its members. A group DSM does not have is an error.",
		Attributes: map[string]schema.Attribute{
			"name":        schema.StringAttribute{Description: "Group name, exactly as DSM lists it.", Required: true},
			"gid":         schema.Int64Attribute{Description: "Group ID.", Computed: true},
			"description": schema.StringAttribute{Description: "Description.", Computed: true},
			"members": schema.SetAttribute{
				Description: "The local users in the group; for `users`, every local user.",
				ElementType: types.StringType,
				Computed:    true,
			},
		},
	}
}

func (d *groupDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *groupDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config groupDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := config.Name.ValueString()

	observed, found, err := readMembers(ctx, d.data.Client, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM group", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "No such group", fmt.Sprintf("DSM has no local group named exactly %q.", name))
		return
	}

	members, diags := types.SetValueFrom(ctx, types.StringType, observed.members)
	resp.Diagnostics.Append(diags...)

	resp.Diagnostics.Append(resp.State.Set(ctx, groupDataSourceModel{
		Name:        types.StringValue(name),
		GID:         types.Int64PointerValue(observed.group.GID),
		Description: types.StringPointerValue(observed.group.Description),
		Members:     members,
	})...)
}

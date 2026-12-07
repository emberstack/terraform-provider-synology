package accountpolicy

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmaccountpolicy "github.com/emberstack/terraform-provider-synology/internal/dsm/accountpolicy"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*usernamePolicyDataSource)(nil)

// NewUsernamePolicyDataSource returns the synology_username_policy data
// source.
func NewUsernamePolicyDataSource() datasource.DataSource {
	return &usernamePolicyDataSource{}
}

type usernamePolicyDataSource struct {
	data *kit.ProviderData
}

type usernamePolicyDataSourceModel struct {
	CommonNames types.List `tfsdk:"common_names"`
}

func (d *usernamePolicyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_username_policy"
}

func (d *usernamePolicyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's user-name policy: the common user names, such as `root` and `test`, that DSM's own dialog refuses for a " +
			"new or renamed user because attackers try them first. DSM offers no setting for it; the list is fixed.",
		Attributes: map[string]schema.Attribute{
			"common_names": schema.ListAttribute{
				Description: "The names, lower case, in DSM's order. DSM's dialog compares a new name with them case-insensitively.",
				ElementType: types.StringType,
				Computed:    true,
			},
		},
	}
}

func (d *usernamePolicyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *usernamePolicyDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	names, err := dsmaccountpolicy.CommonUsernames(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM user-name policy", err)
		return
	}

	list, diags := types.ListValueFrom(ctx, types.StringType, names)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, usernamePolicyDataSourceModel{CommonNames: list})...)
}

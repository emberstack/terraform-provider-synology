package security

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*firewallProfilesDataSource)(nil)

// NewFirewallProfilesDataSource returns the synology_firewall_profiles data
// source.
func NewFirewallProfilesDataSource() datasource.DataSource {
	return &firewallProfilesDataSource{}
}

type firewallProfilesDataSource struct {
	data *kit.ProviderData
}

type namesModel struct {
	Names []types.String `tfsdk:"names"`
}

func stringValues(in []string) []types.String {
	out := make([]types.String, 0, len(in))
	for _, s := range in {
		out = append(out, types.StringValue(s))
	}

	return out
}

func (d *firewallProfilesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall_profiles"
}

func (d *firewallProfilesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the names of DSM's firewall profiles. `synology_firewall` says which one is in force.",
		Attributes: map[string]schema.Attribute{
			"names": schema.ListAttribute{Description: "Profile names, sorted.", ElementType: types.StringType, Computed: true},
		},
	}
}

func (d *firewallProfilesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *firewallProfilesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	names, err := dsmsecurity.ProfileNames(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM firewall profiles", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &namesModel{Names: stringValues(names)})...)
}

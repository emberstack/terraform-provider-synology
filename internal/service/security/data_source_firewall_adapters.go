package security

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*firewallAdaptersDataSource)(nil)

// NewFirewallAdaptersDataSource returns the synology_firewall_adapters data
// source.
func NewFirewallAdaptersDataSource() datasource.DataSource {
	return &firewallAdaptersDataSource{}
}

type firewallAdaptersDataSource struct {
	data *kit.ProviderData
}

func (d *firewallAdaptersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall_adapters"
}

func (d *firewallAdaptersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the adapters DSM's firewall keys rules by: `global` (every interface), each network interface, and " +
			"`vpn`.",
		Attributes: map[string]schema.Attribute{
			"names": schema.ListAttribute{Description: "Adapter names, sorted.", ElementType: types.StringType, Computed: true},
		},
	}
}

func (d *firewallAdaptersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *firewallAdaptersDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	names, err := dsmsecurity.AdapterNames(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM firewall adapters", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &namesModel{Names: stringValues(names)})...)
}

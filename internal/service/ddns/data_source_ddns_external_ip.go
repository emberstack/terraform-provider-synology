// Package ddns holds synology_ddns_external_ip and synology_ddns_interfaces:
// the addresses DSM reports for itself.
package ddns

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmddns "github.com/emberstack/terraform-provider-synology/internal/dsm/ddns"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*ddnsExternalIPDataSource)(nil)

// NewDDNSExternalIPDataSource returns the synology_ddns_external_ip data
// source.
func NewDDNSExternalIPDataSource() datasource.DataSource {
	return &ddnsExternalIPDataSource{}
}

type ddnsExternalIPDataSource struct {
	data *kit.ProviderData
}

type externalIPModel struct {
	Addresses []externalAddressModel `tfsdk:"addresses"`
}

type externalAddressModel struct {
	Type types.String `tfsdk:"type"`
	IPv4 types.String `tfsdk:"ipv4"`
	IPv6 types.String `tfsdk:"ipv6"`
}

func (d *ddnsExternalIPDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ddns_external_ip"
}

func (d *ddnsExternalIPDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The external address DSM is seen from on the Internet, as Control Panel > External Access > DDNS shows it. DSM " +
			"asks a Synology service on the Internet each time, so the value can change between runs, and the read can be slow or " +
			"report no address when DSM is offline.",
		Attributes: map[string]schema.Attribute{
			"addresses": schema.ListNestedAttribute{
				Description: "One entry per connection DSM reports, sorted by type.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{Description: "`WAN`, or a high-availability node such as `ha0`.", Computed: true},
						"ipv4": schema.StringAttribute{Description: "The external IPv4 address; null when DSM reports none.", Computed: true},
						"ipv6": schema.StringAttribute{Description: "The external IPv6 address; null when DSM reports none.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *ddnsExternalIPDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *ddnsExternalIPDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	addresses, err := dsmddns.ExternalAddresses(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM's external address", err)
		return
	}

	state := externalIPModel{Addresses: make([]externalAddressModel, 0, len(addresses))}
	for _, a := range addresses {
		state.Addresses = append(state.Addresses, externalAddressModel{
			Type: types.StringValue(a.Type), IPv4: types.StringPointerValue(a.IPv4), IPv6: types.StringPointerValue(a.IPv6),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

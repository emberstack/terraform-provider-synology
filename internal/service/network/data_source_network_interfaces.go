package network

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmnetwork "github.com/emberstack/terraform-provider-synology/internal/dsm/network"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*networkInterfacesDataSource)(nil)

// NewNetworkInterfacesDataSource returns the synology_network_interfaces data
// source.
func NewNetworkInterfacesDataSource() datasource.DataSource {
	return &networkInterfacesDataSource{}
}

type networkInterfacesDataSource struct {
	data *kit.ProviderData
}

type networkInterfacesDataSourceModel struct {
	OpenVSwitch types.Bool                  `tfsdk:"open_vswitch_enabled"`
	Interfaces  []networkInterfaceItemModel `tfsdk:"interfaces"`
}

type networkInterfaceItemModel struct {
	Name    types.String `tfsdk:"name"`
	Type    types.String `tfsdk:"type"`
	Status  types.String `tfsdk:"status"`
	IPv4    types.String `tfsdk:"ipv4"`
	Netmask types.String `tfsdk:"netmask"`
	Gateway types.String `tfsdk:"gateway"`
	DNS     types.String `tfsdk:"dns"`
	DHCP    types.Bool   `tfsdk:"dhcp"`
	MTU     types.Int64  `tfsdk:"mtu"`
	Speed   types.Int64  `tfsdk:"speed"`
	VLANID  types.Int64  `tfsdk:"vlan_id"`
	MAC     types.String `tfsdk:"mac"`
	IPv6    types.List   `tfsdk:"ipv6"`
}

func (d *networkInterfacesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_network_interfaces"
}

func (d *networkInterfacesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists DSM's network interfaces (Control Panel > Network > Network Interface): Ethernet ports, bonds and PPPoE, " +
			"with their addresses and status, and whether Open vSwitch is on. Read only. A field DSM does not return is null; " +
			"gateway, DNS, MTU, VLAN and IPv6 details are known for Ethernet ports only.",
		Attributes: map[string]schema.Attribute{
			"open_vswitch_enabled": schema.BoolAttribute{Description: "Whether Open vSwitch is on.", Computed: true},
			"interfaces": schema.ListNestedAttribute{
				Description: "Interfaces, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":    schema.StringAttribute{Description: "Interface name, such as `eth0`, `bond0` or `pppoe`; with Open vSwitch on, DSM may name a port `ovs_eth0`, and its Ethernet details are those of `eth0`.", Computed: true},
						"type":    schema.StringAttribute{Description: "DSM's interface type, such as `lan` or `pppoe`.", Computed: true},
						"status":  schema.StringAttribute{Description: "Link status, such as `connected` or `disconnected`.", Computed: true},
						"ipv4":    schema.StringAttribute{Description: "IPv4 address; empty when the interface has none.", Computed: true},
						"netmask": schema.StringAttribute{Description: "IPv4 netmask, such as `255.255.255.0`; empty when the interface has none.", Computed: true},
						"gateway": schema.StringAttribute{Description: "IPv4 gateway of an Ethernet port.", Computed: true},
						"dns":     schema.StringAttribute{Description: "DNS server of an Ethernet port.", Computed: true},
						"dhcp":    schema.BoolAttribute{Description: "Whether the interface gets its address from DHCP.", Computed: true},
						"mtu":     schema.Int64Attribute{Description: "MTU of an Ethernet port, in bytes.", Computed: true},
						"speed":   schema.Int64Attribute{Description: "Link speed in Mbit/s as DSM reports it; 0 when DSM does not know it, as on a virtual DSM.", Computed: true},
						"vlan_id": schema.Int64Attribute{Description: "VLAN ID of an Ethernet port with VLAN tagging on; null otherwise.", Computed: true},
						"mac":     schema.StringAttribute{Description: "MAC address as DSM writes it, such as `00-11-32-aa-bb-cc`; null when DSM does not report one.", Computed: true},
						"ipv6": schema.ListAttribute{
							Description: "IPv6 addresses of an Ethernet port, with their prefix length where DSM gives one; null for other interfaces.",
							Computed:    true,
							ElementType: types.StringType,
						},
					},
				},
			},
		},
	}
}

func (d *networkInterfacesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *networkInterfacesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	c := d.data.Client

	interfaces, err := dsmnetwork.Interfaces(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM network interfaces", err)
		return
	}

	ovs, err := dsmnetwork.OpenVSwitch(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Open vSwitch setting", err)
		return
	}

	state := networkInterfacesDataSourceModel{OpenVSwitch: types.BoolValue(ovs), Interfaces: make([]networkInterfaceItemModel, 0, len(interfaces))}

	for _, it := range interfaces {
		ipv6 := types.ListNull(types.StringType)
		if it.IPv6 != nil {
			v, diags := types.ListValueFrom(ctx, types.StringType, it.IPv6)
			resp.Diagnostics.Append(diags...)
			ipv6 = v
		}

		state.Interfaces = append(state.Interfaces, networkInterfaceItemModel{
			Name:    types.StringValue(it.Name),
			Type:    types.StringPointerValue(it.Type),
			Status:  types.StringPointerValue(it.Status),
			IPv4:    types.StringPointerValue(it.IPv4),
			Netmask: types.StringPointerValue(it.Netmask),
			Gateway: types.StringPointerValue(it.Gateway),
			DNS:     types.StringPointerValue(it.DNS),
			DHCP:    types.BoolPointerValue(it.DHCP),
			MTU:     types.Int64PointerValue(it.MTU),
			Speed:   types.Int64PointerValue(it.Speed),
			VLANID:  types.Int64PointerValue(it.VLANID),
			MAC:     types.StringPointerValue(it.MAC),
			IPv6:    ipv6,
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

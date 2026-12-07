package network

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmnetwork "github.com/emberstack/terraform-provider-synology/internal/dsm/network"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*networkBondsDataSource)(nil)

// NewNetworkBondsDataSource returns the synology_network_bonds data source.
func NewNetworkBondsDataSource() datasource.DataSource {
	return &networkBondsDataSource{}
}

type networkBondsDataSource struct {
	data *kit.ProviderData
}

type networkBondsDataSourceModel struct {
	Bonds []networkBondItemModel `tfsdk:"bonds"`
}

type networkBondItemModel struct {
	Name    types.String `tfsdk:"name"`
	Status  types.String `tfsdk:"status"`
	Mode    types.String `tfsdk:"mode"`
	IPv4    types.String `tfsdk:"ipv4"`
	Netmask types.String `tfsdk:"netmask"`
	DHCP    types.Bool   `tfsdk:"dhcp"`
	Members types.List   `tfsdk:"members"`
}

func (d *networkBondsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_network_bonds"
}

func (d *networkBondsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists DSM's link aggregations (bonds, Control Panel > Network > Network Interface) and their member ports. " +
			"Read only. A field DSM does not return is null. The bond fields are the ones DSM's own pages read; they have not been " +
			"recorded from a DSM that has a bond.",
		Attributes: map[string]schema.Attribute{
			"bonds": schema.ListNestedAttribute{
				Description: "Bonds, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":    schema.StringAttribute{Description: "Bond name, such as `bond0`.", Computed: true},
						"status":  schema.StringAttribute{Description: "Link status, such as `connected`.", Computed: true},
						"mode":    schema.StringAttribute{Description: "DSM's bond mode, as DSM reports it.", Computed: true},
						"ipv4":    schema.StringAttribute{Description: "IPv4 address; empty when the bond has none.", Computed: true},
						"netmask": schema.StringAttribute{Description: "IPv4 netmask.", Computed: true},
						"dhcp":    schema.BoolAttribute{Description: "Whether the bond gets its address from DHCP.", Computed: true},
						"members": schema.ListAttribute{Description: "Member ports, sorted, such as `eth0`.", Computed: true, ElementType: types.StringType},
					},
				},
			},
		},
	}
}

func (d *networkBondsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *networkBondsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	bonds, err := dsmnetwork.Bonds(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM network bonds", err)
		return
	}

	state := networkBondsDataSourceModel{Bonds: make([]networkBondItemModel, 0, len(bonds))}

	for _, b := range bonds {
		members, diags := types.ListValueFrom(ctx, types.StringType, b.Members)
		resp.Diagnostics.Append(diags...)

		state.Bonds = append(state.Bonds, networkBondItemModel{
			Name:    types.StringValue(b.Name),
			Status:  types.StringPointerValue(b.Status),
			Mode:    types.StringPointerValue(b.Mode),
			IPv4:    types.StringPointerValue(b.IPv4),
			Netmask: types.StringPointerValue(b.Netmask),
			DHCP:    types.BoolPointerValue(b.DHCP),
			Members: members,
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

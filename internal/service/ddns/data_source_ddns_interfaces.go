package ddns

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmddns "github.com/emberstack/terraform-provider-synology/internal/dsm/ddns"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*ddnsInterfacesDataSource)(nil)

// NewDDNSInterfacesDataSource returns the synology_ddns_interfaces data
// source.
func NewDDNSInterfacesDataSource() datasource.DataSource {
	return &ddnsInterfacesDataSource{}
}

type ddnsInterfacesDataSource struct {
	data *kit.ProviderData
}

type interfacesModel struct {
	Interfaces []interfaceModel `tfsdk:"interfaces"`
}

type interfaceModel struct {
	Name types.String   `tfsdk:"name"`
	IPv4 types.String   `tfsdk:"ipv4"`
	IPv6 []types.String `tfsdk:"ipv6"`
}

func (d *ddnsInterfacesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ddns_interfaces"
}

func (d *ddnsInterfacesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's network interfaces and their addresses, as the DDNS settings offer them.",
		Attributes: map[string]schema.Attribute{
			"interfaces": schema.ListNestedAttribute{
				Description: "Interfaces, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{Description: "Interface name, such as `eth0` or `bond0`.", Computed: true},
						"ipv4": schema.StringAttribute{Description: "The IPv4 address; null when it has none.", Computed: true},
						"ipv6": schema.ListAttribute{Description: "The IPv6 addresses.", ElementType: types.StringType, Computed: true},
					},
				},
			},
		},
	}
}

func (d *ddnsInterfacesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *ddnsInterfacesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	interfaces, err := dsmddns.Interfaces(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM's network interfaces", err)
		return
	}

	state := interfacesModel{Interfaces: make([]interfaceModel, 0, len(interfaces))}
	for _, i := range interfaces {
		m := interfaceModel{Name: types.StringValue(i.Name), IPv4: types.StringPointerValue(i.IPv4), IPv6: []types.String{}}
		for _, a := range i.IPv6 {
			m.IPv6 = append(m.IPv6, types.StringValue(a))
		}

		state.Interfaces = append(state.Interfaces, m)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

package container

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*containerNetworksDataSource)(nil)

// NewContainerNetworksDataSource returns the synology_container_networks
// data source.
func NewContainerNetworksDataSource() datasource.DataSource {
	return &containerNetworksDataSource{}
}

type containerNetworksDataSource struct {
	data *kit.ProviderData
}

type containerNetworksDataSourceModel struct {
	Networks []containerNetworksItemModel `tfsdk:"networks"`
}

type containerNetworksItemModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Driver      types.String `tfsdk:"driver"`
	Subnet      types.String `tfsdk:"subnet"`
	Gateway     types.String `tfsdk:"gateway"`
	IPRange     types.String `tfsdk:"ip_range"`
	EnableIPv6  types.Bool   `tfsdk:"enable_ipv6"`
	IPv6Subnet  types.String `tfsdk:"ipv6_subnet"`
	IPv6Gateway types.String `tfsdk:"ipv6_gateway"`
	IPv6IPRange types.String `tfsdk:"ipv6_ip_range"`
	Containers  types.List   `tfsdk:"containers"`
}

func (d *containerNetworksDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_networks"
}

func (d *containerNetworksDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every Docker network of Container Manager: Docker's own (`bridge`, `host`), those compose projects made, " +
			"such as macvlan networks, and standalone ones. A value a network does not have is null.",
		Attributes: map[string]schema.Attribute{
			"networks": schema.ListNestedAttribute{
				Description: "Networks, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":            schema.StringAttribute{Description: "Docker's id for the network.", Computed: true},
						"name":          schema.StringAttribute{Description: "Network name.", Computed: true},
						"driver":        schema.StringAttribute{Description: "Docker's network driver, such as `bridge`, `host` or `macvlan`.", Computed: true},
						"subnet":        schema.StringAttribute{Description: "IPv4 subnet in CIDR notation.", Computed: true},
						"gateway":       schema.StringAttribute{Description: "IPv4 gateway.", Computed: true},
						"ip_range":      schema.StringAttribute{Description: "The part of the subnet Docker hands addresses out of.", Computed: true},
						"enable_ipv6":   schema.BoolAttribute{Description: "Whether the network has IPv6.", Computed: true},
						"ipv6_subnet":   schema.StringAttribute{Description: "IPv6 subnet in CIDR notation.", Computed: true},
						"ipv6_gateway":  schema.StringAttribute{Description: "IPv6 gateway.", Computed: true},
						"ipv6_ip_range": schema.StringAttribute{Description: "The part of the IPv6 subnet Docker hands addresses out of.", Computed: true},
						"containers": schema.ListAttribute{
							Description: "Names of the containers connected to the network, sorted.",
							ElementType: types.StringType,
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (d *containerNetworksDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *containerNetworksDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	networks, err := dsmcontainer.Networks(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker networks", err)
		return
	}

	state := containerNetworksDataSourceModel{Networks: make([]containerNetworksItemModel, 0, len(networks))}
	for _, n := range networks {
		state.Networks = append(state.Networks, containerNetworksItemModel{
			ID: types.StringValue(n.ID), Name: types.StringValue(n.Name), Driver: orNull(n.Driver),
			Subnet: orNull(n.Subnet), Gateway: orNull(n.Gateway), IPRange: orNull(n.IPRange), EnableIPv6: types.BoolValue(n.IPv6),
			IPv6Subnet: orNull(dsm.Deref(n.IPv6Subnet)), IPv6Gateway: orNull(dsm.Deref(n.IPv6Gateway)), IPv6IPRange: orNull(dsm.Deref(n.IPv6IPRange)),
			Containers: stringList(n.Containers),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

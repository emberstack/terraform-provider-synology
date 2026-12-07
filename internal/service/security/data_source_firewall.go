package security

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*firewallDataSource)(nil)

// NewFirewallDataSource returns the synology_firewall data source.
func NewFirewallDataSource() datasource.DataSource {
	return &firewallDataSource{}
}

type firewallDataSource struct {
	data *kit.ProviderData
}

type firewallModel struct {
	Enabled          types.Bool   `tfsdk:"enabled"`
	Profile          types.String `tfsdk:"profile"`
	PortCheckEnabled types.Bool   `tfsdk:"port_check_enabled"`
}

func (d *firewallDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall"
}

func (d *firewallDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads the state of DSM's firewall (Control Panel > Security > Firewall). The provider does not change the " +
			"firewall. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"enabled": schema.BoolAttribute{Description: "Whether the firewall is on.", Computed: true},
			"profile": schema.StringAttribute{Description: "The firewall profile in force, such as `default`.", Computed: true},
			"port_check_enabled": schema.BoolAttribute{
				Description: "Whether DSM checks the firewall rules when a service or package opens ports, and offers to allow them.",
				Computed:    true,
			},
		},
	}
}

func (d *firewallDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *firewallDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	fw, err := dsmsecurity.GetFirewall(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM firewall", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &firewallModel{
		Enabled:          types.BoolPointerValue(fw.Enabled),
		Profile:          types.StringPointerValue(fw.Profile),
		PortCheckEnabled: types.BoolPointerValue(fw.PortCheck),
	})...)
}

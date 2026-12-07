package security

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*firewallGeoipCountriesDataSource)(nil)

// NewFirewallGeoipCountriesDataSource returns the
// synology_firewall_geoip_countries data source.
func NewFirewallGeoipCountriesDataSource() datasource.DataSource {
	return &firewallGeoipCountriesDataSource{}
}

type firewallGeoipCountriesDataSource struct {
	data *kit.ProviderData
}

type codesModel struct {
	Codes []types.String `tfsdk:"codes"`
}

func (d *firewallGeoipCountriesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall_geoip_countries"
}

func (d *firewallGeoipCountriesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the countries DSM's GeoIP database knows, which firewall rules can match by location. The address " +
			"ranges of each country are not read: they are too large for state.",
		Attributes: map[string]schema.Attribute{
			"codes": schema.ListAttribute{
				Description: "Country codes (ISO 3166-1 alpha-2, plus entries of DSM's own such as `A1`), sorted.",
				ElementType: types.StringType,
				Computed:    true,
			},
		},
	}
}

func (d *firewallGeoipCountriesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *firewallGeoipCountriesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	codes, err := dsmsecurity.CountryCodes(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM GeoIP countries", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &codesModel{Codes: stringValues(codes)})...)
}

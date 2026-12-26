package appportal

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"

	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*appPortalReverseProxiesDataSource)(nil)

// NewAppPortalReverseProxiesDataSource returns the
// synology_appportal_reverse_proxies data source.
func NewAppPortalReverseProxiesDataSource() datasource.DataSource {
	return &appPortalReverseProxiesDataSource{}
}

type appPortalReverseProxiesDataSource struct {
	data *kit.ProviderData
}

type reverseProxiesModel struct {
	Rules []reverseProxyModel `tfsdk:"rules"`
}

func (d *appPortalReverseProxiesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_appportal_reverse_proxies"
}

func dsEndpoint(description string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Description: description,
		Computed:    true,
		Attributes: map[string]schema.Attribute{
			"protocol": schema.StringAttribute{Description: "`http` or `https`.", Computed: true},
			"hostname": schema.StringAttribute{Description: "Host name or address; null on a source that answers every host.", Computed: true},
			"port":     schema.Int64Attribute{Description: "Port.", Computed: true},
		},
	}
}

func (d *appPortalReverseProxiesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every reverse proxy rule of DSM's Login Portal, managed or not. The values of their custom headers, which can hold " +
			"credentials for a destination, are stored in state.",
		Attributes: map[string]schema.Attribute{
			"rules": schema.ListNestedAttribute{
				Description: "Rules, sorted by description, then id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":                        schema.StringAttribute{Description: "DSM's UUID for the rule.", Computed: true},
						"description":               schema.StringAttribute{Description: "The rule's description.", Computed: true},
						"source":                    dsEndpoint("Where DSM answers."),
						"destination":               dsEndpoint("Where DSM forwards requests."),
						"hsts":                      schema.BoolAttribute{Description: "Whether DSM sends HTTP Strict Transport Security.", Computed: true},
						"access_control_profile_id": schema.StringAttribute{Description: "The access control profile's UUID, or null.", Computed: true},
						"custom_headers": schema.ListNestedAttribute{
							Description: "Headers DSM sets on forwarded requests, in order.",
							Computed:    true,
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"name":  schema.StringAttribute{Description: "Header name.", Computed: true},
									"value": schema.StringAttribute{Description: "Header value.", Computed: true},
								},
							},
						},
						"connect_timeout":             schema.Int64Attribute{Description: "Connect timeout, in seconds.", Computed: true},
						"send_timeout":                schema.Int64Attribute{Description: "Send timeout, in seconds.", Computed: true},
						"read_timeout":                schema.Int64Attribute{Description: "Read timeout, in seconds.", Computed: true},
						"http_version":                schema.StringAttribute{Description: "HTTP version towards the destination, `1.0` or `1.1`.", Computed: true},
						"use_destination_error_pages": schema.BoolAttribute{Description: "Whether clients see the destination's error pages.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *appPortalReverseProxiesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *appPortalReverseProxiesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	rules, err := dsmappportal.Rules(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM reverse proxy rules", err)
		return
	}

	state := reverseProxiesModel{Rules: make([]reverseProxyModel, 0, len(rules))}
	for _, rule := range rules {
		state.Rules = append(state.Rules, modelFromRule(rule, &resp.Diagnostics))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

package appportal

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*reverseProxiesDataSource)(nil)

// NewAppPortalReverseProxiesDataSource returns the
// synology_appportal_reverse_proxies data source.
func NewAppPortalReverseProxiesDataSource() datasource.DataSource {
	return &reverseProxiesDataSource{}
}

type reverseProxiesDataSource struct {
	data *kit.ProviderData
}

var ruleItemTypes = map[string]attr.Type{
	"id":                          types.StringType,
	"description":                 types.StringType,
	"source":                      types.ObjectType{AttrTypes: endpointTypes},
	"destination":                 types.ObjectType{AttrTypes: endpointTypes},
	"hsts":                        types.BoolType,
	"access_control_profile_id":   types.StringType,
	"custom_headers":              types.ListType{ElemType: types.ObjectType{AttrTypes: headerTypes}},
	"connect_timeout":             types.Int64Type,
	"send_timeout":                types.Int64Type,
	"read_timeout":                types.Int64Type,
	"http_version":                types.StringType,
	"use_destination_error_pages": types.BoolType,
}

func (d *reverseProxiesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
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

func (d *reverseProxiesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every reverse proxy rule of DSM's Login Portal.",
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

func (d *reverseProxiesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func ruleValue(rule dsmappportal.Rule, diags *diag.Diagnostics) attr.Value {
	endpoint := func(e dsmappportal.Endpoint) attr.Value {
		v, d := types.ObjectValue(endpointTypes, map[string]attr.Value{
			"protocol": types.StringValue(protocolName(e.Protocol)),
			"hostname": types.StringPointerValue(e.Host),
			"port":     types.Int64Value(e.Port),
		})
		diags.Append(d...)

		return v
	}

	headers := make([]attr.Value, 0, len(rule.Headers))
	for _, h := range rule.Headers {
		v, d := types.ObjectValue(headerTypes, map[string]attr.Value{"name": types.StringValue(h.Name), "value": types.StringValue(h.Value)})
		diags.Append(d...)
		headers = append(headers, v)
	}

	list, d := types.ListValue(types.ObjectType{AttrTypes: headerTypes}, headers)
	diags.Append(d...)

	v, d := types.ObjectValue(ruleItemTypes, map[string]attr.Value{
		"id":                          types.StringValue(rule.UUID),
		"description":                 types.StringValue(rule.Description),
		"source":                      endpoint(rule.Source),
		"destination":                 endpoint(rule.Destination),
		"hsts":                        types.BoolValue(rule.HSTS),
		"access_control_profile_id":   types.StringPointerValue(rule.Profile),
		"custom_headers":              list,
		"connect_timeout":             types.Int64Value(rule.ConnectTimeout),
		"send_timeout":                types.Int64Value(rule.SendTimeout),
		"read_timeout":                types.Int64Value(rule.ReadTimeout),
		"http_version":                types.StringValue(httpVersionName(rule.HTTPVersion)),
		"use_destination_error_pages": types.BoolValue(!rule.InterceptErrors),
	})
	diags.Append(d...)

	return v
}

func (d *reverseProxiesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	rules, err := dsmappportal.Rules(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM reverse proxy rules", err)
		return
	}

	items := make([]attr.Value, 0, len(rules))
	for _, rule := range rules {
		items = append(items, ruleValue(rule, &resp.Diagnostics))
	}

	list, diags := types.ListValue(types.ObjectType{AttrTypes: ruleItemTypes}, items)
	resp.Diagnostics.Append(diags...)

	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, rootPath("rules"), list)...)
	}
}

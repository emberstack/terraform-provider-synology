// Package apiinfo holds the synology_api_info data source.
package apiinfo

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*apiInfoDataSource)(nil)

// NewAPIInfoDataSource returns the synology_api_info data source.
func NewAPIInfoDataSource() datasource.DataSource {
	return &apiInfoDataSource{}
}

type apiInfoDataSource struct {
	data *kit.ProviderData
}

type apiInfoDataSourceModel struct {
	Names types.List `tfsdk:"names"`
	APIs  types.Map  `tfsdk:"apis"`
}

var apiInfoAttrTypes = map[string]attr.Type{
	"path":           types.StringType,
	"min_version":    types.Int64Type,
	"max_version":    types.Int64Type,
	"request_format": types.StringType,
}

func (d *apiInfoDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_info"
}

func (d *apiInfoDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the Web APIs DSM exposes, with their CGI path and supported versions. Needs no credentials, so it also checks the endpoint and TLS settings.",
		Attributes: map[string]schema.Attribute{
			"names": schema.ListAttribute{
				Description: "API names to look up, such as `SYNO.API.Auth`. Omit to list every API; an empty list returns none.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"apis": schema.MapNestedAttribute{
				Description: "APIs keyed by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"path": schema.StringAttribute{
							Description: "CGI path below /webapi/.",
							Computed:    true,
						},
						"min_version": schema.Int64Attribute{
							Description: "Lowest supported version.",
							Computed:    true,
						},
						"max_version": schema.Int64Attribute{
							Description: "Highest supported version.",
							Computed:    true,
						},
						"request_format": schema.StringAttribute{
							Description: "Request format DSM advertises, such as `JSON`. Empty when DSM reports none.",
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (d *apiInfoDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *apiInfoDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state apiInfoDataSourceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var names []string
	if !state.Names.IsNull() {
		resp.Diagnostics.Append(state.Names.ElementsAs(ctx, &names, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	infos, err := d.data.Client.APIInfo(ctx, names)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM API info", err)
		return
	}

	// The client lists every API for no names; an empty list asks for none.
	if !state.Names.IsNull() && len(names) == 0 {
		clear(infos)
	}

	elems := make(map[string]attr.Value, len(infos))
	for name, info := range infos {
		obj, diags := types.ObjectValue(apiInfoAttrTypes, map[string]attr.Value{
			"path":           types.StringValue(info.Path),
			"min_version":    types.Int64Value(info.MinVersion),
			"max_version":    types.Int64Value(info.MaxVersion),
			"request_format": types.StringValue(info.RequestFormat),
		})
		resp.Diagnostics.Append(diags...)
		elems[name] = obj
	}

	if resp.Diagnostics.HasError() {
		return
	}

	apis, diags := types.MapValue(types.ObjectType{AttrTypes: apiInfoAttrTypes}, elems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	state.APIs = apis

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

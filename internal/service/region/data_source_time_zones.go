package region

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmregion "github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*timeZonesDataSource)(nil)

// NewTimeZonesDataSource returns the synology_time_zones data source.
func NewTimeZonesDataSource() datasource.DataSource {
	return &timeZonesDataSource{}
}

type timeZonesDataSource struct {
	data *kit.ProviderData
}

type timeZonesModel struct {
	Zones []timeZoneModel `tfsdk:"zones"`
}

type timeZoneModel struct {
	Name          types.String `tfsdk:"name"`
	Display       types.String `tfsdk:"display"`
	OffsetSeconds types.Int64  `tfsdk:"offset_seconds"`
}

func (d *timeZonesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_time_zones"
}

func (d *timeZonesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the time zones DSM offers, in DSM's order (by offset). `synology_time` takes a `name`.",
		Attributes: map[string]schema.Attribute{
			"zones": schema.ListNestedAttribute{
				Description: "The time zones.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":           schema.StringAttribute{Description: "DSM's name for the zone, such as `Athens`.", Computed: true},
						"display":        schema.StringAttribute{Description: "The label DSM shows, with the offset and the places in the zone.", Computed: true},
						"offset_seconds": schema.Int64Attribute{Description: "The standard offset from UTC, in seconds.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *timeZonesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *timeZonesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	zones, err := dsmregion.ListZones(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM time zones", err)
		return
	}

	state := timeZonesModel{Zones: make([]timeZoneModel, 0, len(zones))}
	for _, z := range zones {
		state.Zones = append(state.Zones, timeZoneModel{
			Name:          types.StringValue(z.Name),
			Display:       types.StringValue(z.Display),
			OffsetSeconds: types.Int64Value(z.Offset),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

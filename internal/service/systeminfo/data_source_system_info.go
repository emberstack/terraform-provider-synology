// Package systeminfo holds the synology_system_info data source.
package systeminfo

import (
	"context"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmsysteminfo "github.com/emberstack/terraform-provider-synology/internal/dsm/systeminfo"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*systemInfoDataSource)(nil)

// NewSystemInfoDataSource returns the synology_system_info data source.
func NewSystemInfoDataSource() datasource.DataSource {
	return &systemInfoDataSource{}
}

type systemInfoDataSource struct {
	data *kit.ProviderData
}

type systemInfoDataSourceModel struct {
	Model          types.String `tfsdk:"model"`
	Version        types.String `tfsdk:"version"`
	ProductVersion types.String `tfsdk:"product_version"`
	BuildNumber    types.Int64  `tfsdk:"build_number"`
	UpdateNumber   types.Int64  `tfsdk:"update_number"`
	Serial         types.String `tfsdk:"serial"`
	TimeZone       types.String `tfsdk:"time_zone"`
	Tested         types.Bool   `tfsdk:"tested"`
}

func (d *systemInfoDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_system_info"
}

func (d *systemInfoDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads what DSM reports about itself in Control Panel > Info Center: its model, DSM version, serial number and time zone, " +
			"and whether it runs the DSM release the provider is tested against. Values that change on every read, such as the uptime, are left out. " +
			"A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"model": schema.StringAttribute{
				Description: "Model, such as `DS923+`.",
				Computed:    true,
			},
			"version": schema.StringAttribute{
				Description: "DSM version as DSM reports it, such as `DSM 7.4.1-90080 Update 2`.",
				Computed:    true,
			},
			"product_version": schema.StringAttribute{
				Description: "Release number read from `version`, such as `7.4.1`. Null when `version` does not have the form `DSM <release>-<build>[ Update <n>]`.",
				Computed:    true,
			},
			"build_number": schema.Int64Attribute{
				Description: "Build number read from `version`, such as `90080`. Null when `version` does not have the expected form.",
				Computed:    true,
			},
			"update_number": schema.Int64Attribute{
				Description: "Update number read from `version`, such as `2`; `0` for a release without updates. Null when `version` does not have the expected form.",
				Computed:    true,
			},
			"serial": schema.StringAttribute{
				Description: "Serial number.",
				Computed:    true,
			},
			"time_zone": schema.StringAttribute{
				Description: "Time zone name as DSM sets it in Control Panel > Regional Options, such as `Amsterdam`.",
				Computed:    true,
			},
			"tested": schema.BoolAttribute{
				Description: "Whether DSM runs the release the provider is tested against, DSM " + dsmsysteminfo.TestedVersion + "-" +
					strconv.Itoa(dsmsysteminfo.TestedBuild) + " Update " + strconv.Itoa(dsmsysteminfo.TestedUpdate) + ". " +
					"On another release, a method DSM does not advertise as the provider expects fails closed, and other differences may go unnoticed.",
				Computed: true,
			},
		},
	}
}

func (d *systemInfoDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *systemInfoDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	info, err := dsmsysteminfo.Read(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM system information", err)
		return
	}

	state := systemInfoDataSourceModel{
		Model:          types.StringPointerValue(info.Model),
		Version:        types.StringPointerValue(info.Firmware),
		ProductVersion: types.StringPointerValue(info.Version),
		BuildNumber:    types.Int64PointerValue(info.Build),
		UpdateNumber:   types.Int64PointerValue(info.Update),
		Serial:         types.StringPointerValue(info.Serial),
		TimeZone:       types.StringPointerValue(info.TimeZone),
		Tested:         types.BoolValue(info.Tested()),
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

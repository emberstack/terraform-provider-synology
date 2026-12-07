package storage

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*storageDisksDataSource)(nil)

// NewStorageDisksDataSource returns the synology_storage_disks data source.
func NewStorageDisksDataSource() datasource.DataSource {
	return &storageDisksDataSource{}
}

type storageDisksDataSource struct {
	data *kit.ProviderData
}

type storageDisksDataSourceModel struct {
	Disks []storageDiskModel `tfsdk:"disks"`
}

type storageDiskModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Device    types.String `tfsdk:"device"`
	Model     types.String `tfsdk:"model"`
	Vendor    types.String `tfsdk:"vendor"`
	Firmware  types.String `tfsdk:"firmware"`
	Type      types.String `tfsdk:"type"`
	Status    types.String `tfsdk:"status"`
	SizeBytes types.Int64  `tfsdk:"size_bytes"`
}

func (d *storageDisksDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_disks"
}

func (d *storageDisksDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the drives DSM sees (Storage Manager > HDD/SSD). Read only. A field DSM does not return is null. A " +
			"virtual DSM lists none; the fields are read leniently, because they have not been recorded from a DSM with drives.",
		Attributes: map[string]schema.Attribute{
			"disks": schema.ListNestedAttribute{
				Description: "Drives, sorted by id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":         schema.StringAttribute{Description: "DSM's id for the drive, such as `sata1`.", Computed: true},
						"name":       schema.StringAttribute{Description: "Name Storage Manager shows, such as `Drive 1`.", Computed: true},
						"device":     schema.StringAttribute{Description: "Device path, such as `/dev/sata1`.", Computed: true},
						"model":      schema.StringAttribute{Description: "Model.", Computed: true},
						"vendor":     schema.StringAttribute{Description: "Vendor.", Computed: true},
						"firmware":   schema.StringAttribute{Description: "Firmware version.", Computed: true},
						"type":       schema.StringAttribute{Description: "Drive type, such as `SATA` or `SSD`.", Computed: true},
						"status":     schema.StringAttribute{Description: "DSM's status of the drive, such as `normal`.", Computed: true},
						"size_bytes": schema.Int64Attribute{Description: "Size, in bytes.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *storageDisksDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *storageDisksDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	disks, err := dsmstorage.Disks(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM drives", err)
		return
	}

	state := storageDisksDataSourceModel{Disks: make([]storageDiskModel, 0, len(disks))}
	for _, k := range disks {
		state.Disks = append(state.Disks, storageDiskModel{
			ID:        types.StringValue(k.ID),
			Name:      types.StringPointerValue(k.Name),
			Device:    types.StringPointerValue(k.Device),
			Model:     types.StringPointerValue(k.Model),
			Vendor:    types.StringPointerValue(k.Vendor),
			Firmware:  types.StringPointerValue(k.Firmware),
			Type:      types.StringPointerValue(k.Type),
			Status:    types.StringPointerValue(k.Status),
			SizeBytes: types.Int64PointerValue(k.SizeBytes),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

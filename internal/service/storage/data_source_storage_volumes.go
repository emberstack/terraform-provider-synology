package storage

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*storageVolumesDataSource)(nil)

// NewStorageVolumesDataSource returns the synology_storage_volumes data
// source.
func NewStorageVolumesDataSource() datasource.DataSource {
	return &storageVolumesDataSource{}
}

type storageVolumesDataSource struct {
	data *kit.ProviderData
}

type storageVolumesDataSourceModel struct {
	Volumes []volumeModel `tfsdk:"volumes"`
}

type volumeModel struct {
	Path        types.String `tfsdk:"path"`
	ID          types.Int64  `tfsdk:"volume_id"`
	DisplayName types.String `tfsdk:"display_name"`
	Description types.String `tfsdk:"description"`
	FSType      types.String `tfsdk:"fs_type"`
	Status      types.String `tfsdk:"status"`
	RAIDType    types.String `tfsdk:"raid_type"`
	Location    types.String `tfsdk:"location"`
	PoolPath    types.String `tfsdk:"pool_path"`
	SizeBytes   types.Int64  `tfsdk:"size_bytes"`
	FreeBytes   types.Int64  `tfsdk:"free_bytes"`
	Encrypted   types.Bool   `tfsdk:"encrypted"`
	ReadOnly    types.Bool   `tfsdk:"read_only"`
	Crashed     types.Bool   `tfsdk:"crashed"`
	Deduped     types.Bool   `tfsdk:"deduplicated"`
}

// volumeAttributes are a volume's attributes; path is the input of
// synology_storage_volume.
func volumeAttributes(pathInput bool) map[string]schema.Attribute {
	pathAttr := schema.StringAttribute{Description: "Mount path of the volume, such as `/volume1`.", Computed: true}
	if pathInput {
		pathAttr = schema.StringAttribute{Description: "Mount path of the volume to read, such as `/volume1`.", Required: true}
	}

	return map[string]schema.Attribute{
		"path":         pathAttr,
		"volume_id":    schema.Int64Attribute{Description: "DSM's number for the volume.", Computed: true},
		"display_name": schema.StringAttribute{Description: "Name Storage Manager shows, such as `Volume 1`.", Computed: true},
		"description":  schema.StringAttribute{Description: "Description.", Computed: true},
		"fs_type":      schema.StringAttribute{Description: "File system, such as `btrfs` or `ext4`.", Computed: true},
		"status":       schema.StringAttribute{Description: "DSM's status of the volume, such as `normal`.", Computed: true},
		"raid_type":    schema.StringAttribute{Description: "RAID type, such as `basic`, `shr` or `raid_5`.", Computed: true},
		"location":     schema.StringAttribute{Description: "Where the volume lives, such as `internal`.", Computed: true},
		"pool_path":    schema.StringAttribute{Description: "DSM's path of the storage pool the volume is on; empty for a volume that is its own pool.", Computed: true},
		"size_bytes":   schema.Int64Attribute{Description: "Usable size, in bytes.", Computed: true},
		"free_bytes":   schema.Int64Attribute{Description: "Free space, in bytes.", Computed: true},
		"encrypted":    schema.BoolAttribute{Description: "Whether the volume is encrypted.", Computed: true},
		"read_only":    schema.BoolAttribute{Description: "Whether the volume is read only.", Computed: true},
		"crashed":      schema.BoolAttribute{Description: "Whether DSM reports the volume crashed.", Computed: true},
		"deduplicated": schema.BoolAttribute{Description: "Whether data deduplication has run on the volume.", Computed: true},
	}
}

func toVolumeModel(v dsmstorage.Volume) volumeModel {
	return volumeModel{
		Path:        types.StringValue(v.Path),
		ID:          types.Int64PointerValue(v.ID),
		DisplayName: types.StringPointerValue(v.DisplayName),
		Description: types.StringPointerValue(v.Description),
		FSType:      types.StringPointerValue(v.FSType),
		Status:      types.StringPointerValue(v.Status),
		RAIDType:    types.StringPointerValue(v.RAIDType),
		Location:    types.StringPointerValue(v.Location),
		PoolPath:    types.StringPointerValue(v.PoolPath),
		SizeBytes:   types.Int64PointerValue(v.SizeBytes),
		FreeBytes:   types.Int64PointerValue(v.FreeBytes),
		Encrypted:   types.BoolPointerValue(v.Encrypted),
		ReadOnly:    types.BoolPointerValue(v.ReadOnly),
		Crashed:     types.BoolPointerValue(v.Crashed),
		Deduped:     types.BoolPointerValue(v.Deduped),
	}
}

func (d *storageVolumesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_volumes"
}

func (d *storageVolumesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists DSM's internal volumes (Storage Manager) with their file system, status and space. Read only. A field DSM " +
			"does not return is null.",
		Attributes: map[string]schema.Attribute{
			"volumes": schema.ListNestedAttribute{
				Description:  "Volumes, sorted by path.",
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: volumeAttributes(false)},
			},
		},
	}
}

func (d *storageVolumesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *storageVolumesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	volumes, err := dsmstorage.Volumes(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM volumes", err)
		return
	}

	state := storageVolumesDataSourceModel{Volumes: make([]volumeModel, 0, len(volumes))}
	for _, v := range volumes {
		state.Volumes = append(state.Volumes, toVolumeModel(v))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

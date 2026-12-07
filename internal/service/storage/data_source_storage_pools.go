package storage

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*storagePoolsDataSource)(nil)

// NewStoragePoolsDataSource returns the synology_storage_pools data source.
func NewStoragePoolsDataSource() datasource.DataSource {
	return &storagePoolsDataSource{}
}

type storagePoolsDataSource struct {
	data *kit.ProviderData
}

type storagePoolsDataSourceModel struct {
	Pools []storagePoolModel `tfsdk:"pools"`
}

type storagePoolModel struct {
	ID          types.String `tfsdk:"id"`
	Description types.String `tfsdk:"description"`
	Status      types.String `tfsdk:"status"`
	RAIDType    types.String `tfsdk:"raid_type"`
	SizeBytes   types.Int64  `tfsdk:"size_bytes"`
	UsedBytes   types.Int64  `tfsdk:"used_bytes"`
}

func (d *storagePoolsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_pools"
}

func (d *storagePoolsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists DSM's storage pools (Storage Manager). Read only. A field DSM does not return is null. A virtual DSM, " +
			"whose volumes are their own pools, lists none; the fields are read leniently, because they have not been recorded from " +
			"a DSM with a storage pool.",
		Attributes: map[string]schema.Attribute{
			"pools": schema.ListNestedAttribute{
				Description: "Storage pools, sorted by id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":          schema.StringAttribute{Description: "DSM's id for the pool, such as `reuse_1`.", Computed: true},
						"description": schema.StringAttribute{Description: "Description.", Computed: true},
						"status":      schema.StringAttribute{Description: "DSM's status of the pool, such as `normal`.", Computed: true},
						"raid_type":   schema.StringAttribute{Description: "RAID type, such as `shr_without_disk_protect` or `raid_5`.", Computed: true},
						"size_bytes":  schema.Int64Attribute{Description: "Size, in bytes.", Computed: true},
						"used_bytes":  schema.Int64Attribute{Description: "Space allocated to volumes, in bytes.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *storagePoolsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *storagePoolsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	pools, err := dsmstorage.Pools(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM storage pools", err)
		return
	}

	state := storagePoolsDataSourceModel{Pools: make([]storagePoolModel, 0, len(pools))}
	for _, p := range pools {
		state.Pools = append(state.Pools, storagePoolModel{
			ID:          types.StringValue(p.ID),
			Description: types.StringPointerValue(p.Description),
			Status:      types.StringPointerValue(p.Status),
			RAIDType:    types.StringPointerValue(p.RAIDType),
			SizeBytes:   types.Int64PointerValue(p.SizeBytes),
			UsedBytes:   types.Int64PointerValue(p.UsedBytes),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

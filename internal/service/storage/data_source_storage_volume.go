package storage

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"

	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*storageVolumeDataSource)(nil)

// NewStorageVolumeDataSource returns the synology_storage_volume data source.
func NewStorageVolumeDataSource() datasource.DataSource {
	return &storageVolumeDataSource{}
}

type storageVolumeDataSource struct {
	data *kit.ProviderData
}

func (d *storageVolumeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_volume"
}

func (d *storageVolumeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads one of DSM's internal volumes (Storage Manager) by its path, with its file system, status and space. " +
			"Read only. A volume DSM does not list is an error. A field DSM does not return is null.",
		Attributes: volumeAttributes(true),
	}
}

func (d *storageVolumeDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *storageVolumeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config volumeModel

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("path"), &config.Path)...)
	if resp.Diagnostics.HasError() {
		return
	}

	v, found, err := dsmstorage.FindVolume(ctx, d.data.Client, config.Path.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM volumes", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "No such volume",
			fmt.Sprintf("DSM lists no internal volume at %q. See Storage Manager, or synology_storage_volumes, for the volumes DSM has.", config.Path.ValueString()))

		return
	}

	model := toVolumeModel(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

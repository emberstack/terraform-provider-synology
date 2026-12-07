package container

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*containerImagesDataSource)(nil)

// NewContainerImagesDataSource returns the synology_container_images data
// source.
func NewContainerImagesDataSource() datasource.DataSource {
	return &containerImagesDataSource{}
}

type containerImagesDataSource struct {
	data *kit.ProviderData
}

type containerImagesDataSourceModel struct {
	Images []containerImagesItemModel `tfsdk:"images"`
}

type containerImagesItemModel struct {
	ID         types.String `tfsdk:"id"`
	Repository types.String `tfsdk:"repository"`
	Tags       types.List   `tfsdk:"tags"`
	Size       types.Int64  `tfsdk:"size"`
	Created    types.Int64  `tfsdk:"created"`
}

func (d *containerImagesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_images"
}

func (d *containerImagesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the Docker images on DSM (Container Manager > Image), however they were pulled. A value DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"images": schema.ListNestedAttribute{
				Description: "Images, sorted by repository and id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":         schema.StringAttribute{Description: "Docker's id for the image, such as `sha256:…`.", Computed: true},
						"repository": schema.StringAttribute{Description: "Repository, such as `alpine` or `ghcr.io/owner/app`.", Computed: true},
						"tags":       schema.ListAttribute{Description: "Tags the image carries, sorted.", ElementType: types.StringType, Computed: true},
						"size":       schema.Int64Attribute{Description: "Size in bytes.", Computed: true},
						"created":    schema.Int64Attribute{Description: "When the image was built, as a Unix time.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *containerImagesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *containerImagesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	images, err := dsmcontainer.Images(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker images", err)
		return
	}

	state := containerImagesDataSourceModel{Images: make([]containerImagesItemModel, 0, len(images))}
	for _, img := range images {
		state.Images = append(state.Images, containerImagesItemModel{
			ID: types.StringValue(img.ID), Repository: types.StringValue(img.Repository), Tags: stringList(img.Tags),
			Size: types.Int64PointerValue(img.Size), Created: types.Int64PointerValue(img.Created),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

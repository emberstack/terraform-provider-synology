package share

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"

	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*shareDataSource)(nil)

// NewShareDataSource returns the synology_share data source.
func NewShareDataSource() datasource.DataSource {
	return &shareDataSource{}
}

type shareDataSource struct {
	data *kit.ProviderData
}

func (d *shareDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share"
}

func (d *shareDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := shareItemAttributes()
	attrs["name"] = schema.StringAttribute{Description: "Shared folder name, matched exactly.", Required: true}

	resp.Schema = schema.Schema{
		Description: "Reads one shared folder by name, with the same fields as `synology_shares`. A shared folder DSM does not list is an " +
			"error. A field DSM does not return is null.",
		Attributes: attrs,
	}
}

func (d *shareDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *shareDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config shareItemModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := config.Name.ValueString()

	shares, err := dsmshare.ListAll(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folders", err)
		return
	}

	for _, s := range shares {
		if s.Name != nil && *s.Name == name {
			state := shareItem(s)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)

			return
		}
	}

	resp.Diagnostics.AddAttributeError(path.Root("name"), "No such shared folder",
		fmt.Sprintf("DSM lists no shared folder named exactly %q.", name))
}

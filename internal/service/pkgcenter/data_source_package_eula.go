package pkgcenter

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*packageEulaDataSource)(nil)

// NewPackageEulaDataSource returns the synology_package_eula data source.
func NewPackageEulaDataSource() datasource.DataSource {
	return &packageEulaDataSource{}
}

type packageEulaDataSource struct {
	data *kit.ProviderData
}

type packageEulaModel struct {
	Name        types.String `tfsdk:"name"`
	HasEula     types.Bool   `tfsdk:"has_eula"`
	Content     types.String `tfsdk:"content"`
	ContentHash types.String `tfsdk:"content_hash"`
}

func (d *packageEulaDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_package_eula"
}

func (d *packageEulaDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads the licence agreement Package Center shows before it installs a catalogue package. `synology_package` does " +
			"not install a package that has one: install it in Package Center, which records the acceptance, then import it.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The package's id in Package Center, such as `PDFViewer`.",
				Required:    true,
			},
			"has_eula": schema.BoolAttribute{Description: "Whether the package has a licence agreement.", Computed: true},
			"content": schema.StringAttribute{
				Description: "The agreement's text, as Package Center shows it; empty without one.",
				Computed:    true,
			},
			"content_hash": schema.StringAttribute{
				Description: "DSM's hash of the agreement's text, which changes with the text; empty without one.",
				Computed:    true,
			},
		},
	}
}

func (d *packageEulaDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *packageEulaDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config packageEulaModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	e, err := dsmpkgcenter.Eula(ctx, d.data.Client, config.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading the package's licence agreement", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, packageEulaModel{
		Name:        config.Name,
		HasEula:     types.BoolValue(e.Has),
		Content:     types.StringValue(e.Content),
		ContentHash: types.StringValue(e.Hash),
	})...)
}

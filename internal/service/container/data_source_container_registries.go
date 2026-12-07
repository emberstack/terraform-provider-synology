package container

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*containerRegistriesDataSource)(nil)

// NewContainerRegistriesDataSource returns the synology_container_registries
// data source.
func NewContainerRegistriesDataSource() datasource.DataSource {
	return &containerRegistriesDataSource{}
}

type containerRegistriesDataSource struct {
	data *kit.ProviderData
}

type containerRegistriesDataSourceModel struct {
	Active     types.String                   `tfsdk:"active"`
	Registries []containerRegistriesItemModel `tfsdk:"registries"`
}

type containerRegistriesItemModel struct {
	Name            types.String `tfsdk:"name"`
	URL             types.String `tfsdk:"url"`
	Username        types.String `tfsdk:"username"`
	TrustSelfSigned types.Bool   `tfsdk:"trust_self_signed"`
	Builtin         types.Bool   `tfsdk:"builtin"`
	Active          types.Bool   `tfsdk:"active"`
}

func (d *containerRegistriesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_registries"
}

func (d *containerRegistriesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists Container Manager's registry entries (Container Manager > Registry > Settings) and the active one, which " +
			"image search and pulls use. Passwords are never returned.",
		Attributes: map[string]schema.Attribute{
			"active": schema.StringAttribute{Description: "Name of the active registry.", Computed: true},
			"registries": schema.ListNestedAttribute{
				Description: "Registry entries, in DSM's order.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":              schema.StringAttribute{Description: "Entry name.", Computed: true},
						"url":               schema.StringAttribute{Description: "Registry URL.", Computed: true},
						"username":          schema.StringAttribute{Description: "User name the entry signs in with; null for the built-in Docker Hub entry.", Computed: true},
						"trust_self_signed": schema.BoolAttribute{Description: "Whether DSM accepts the registry's self-signed certificate.", Computed: true},
						"builtin":           schema.BoolAttribute{Description: "Whether DSM ships the entry, as it does Docker Hub.", Computed: true},
						"active":            schema.BoolAttribute{Description: "Whether the entry is the active registry.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *containerRegistriesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *containerRegistriesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	list, err := dsmcontainer.Registries(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container registries", err)
		return
	}

	state := containerRegistriesDataSourceModel{Active: types.StringValue(list.Using), Registries: make([]containerRegistriesItemModel, 0, len(list.Registries))}
	for _, r := range list.Registries {
		state.Registries = append(state.Registries, containerRegistriesItemModel{
			Name: types.StringValue(r.Name), URL: types.StringValue(r.URL), Username: types.StringPointerValue(r.Username),
			TrustSelfSigned: types.BoolValue(r.TrustSelfSigned), Builtin: types.BoolValue(r.Builtin), Active: types.BoolValue(r.Name == list.Using),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

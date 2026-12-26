package nfsprivilege

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmnfsprivilege "github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*shareNFSPrivilegesDataSource)(nil)

// NewShareNFSPrivilegesDataSource returns the synology_share_nfs_privileges
// data source.
func NewShareNFSPrivilegesDataSource() datasource.DataSource {
	return &shareNFSPrivilegesDataSource{}
}

type shareNFSPrivilegesDataSource struct {
	data *kit.ProviderData
}

type nfsPrivilegesDataSourceModel struct {
	Share types.String `tfsdk:"share"`
	Rules []ruleModel  `tfsdk:"rules"`
}

func (d *shareNFSPrivilegesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_nfs_privileges"
}

func (d *shareNFSPrivilegesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads the NFS rules of one shared folder, in the order DSM applies them. A shared folder DSM does not have is an error.",
		Attributes: map[string]schema.Attribute{
			"share": schema.StringAttribute{Description: "Shared folder name.", Required: true},
			"rules": schema.ListNestedAttribute{
				Description: "NFS rules, in order.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"client":                    schema.StringAttribute{Description: "Clients the rule admits.", Computed: true},
					"access":                    schema.StringAttribute{Description: "`read_only` or `read_write`.", Computed: true},
					"squash":                    schema.StringAttribute{Description: "User mapping: `none`, `root_to_admin`, `root_to_guest`, `all_to_admin` or `all_to_guest`.", Computed: true},
					"async":                     schema.BoolAttribute{Description: "Writes are answered before they reach the disk.", Computed: true},
					"allow_nonprivileged_ports": schema.BoolAttribute{Description: "Requests from ports above 1023 are accepted.", Computed: true},
					"cross_mount":               schema.BoolAttribute{Description: "Clients may reach mounts below the shared folder.", Computed: true},
					"security":                  schema.SetAttribute{Description: "Security flavours: `sys`, `krb5`, `krb5i`, `krb5p`.", ElementType: types.StringType, Computed: true},
				}},
			},
		},
	}
}

func (d *shareNFSPrivilegesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *shareNFSPrivilegesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state nfsPrivilegesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rules, err := dsmnfsprivilege.Load(ctx, d.data.Client, state.Share.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM NFS rules", err)
		return
	}

	state.Rules = fromRules(rules)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

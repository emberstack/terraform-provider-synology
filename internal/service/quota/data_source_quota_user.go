package quota

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*quotaDataSource)(nil)

// NewQuotaUserDataSource returns the synology_quota_user data source.
func NewQuotaUserDataSource() datasource.DataSource {
	return &quotaDataSource{kind: dsmquota.User}
}

// NewQuotaGroupDataSource returns the synology_quota_group data source.
func NewQuotaGroupDataSource() datasource.DataSource {
	return &quotaDataSource{kind: dsmquota.Group}
}

// quotaDataSource lists one principal's quotas; both types share it.
type quotaDataSource struct {
	kind dsmquota.Kind
	data *kit.ProviderData
}

type quotaRowModel struct {
	Volume       types.String  `tfsdk:"volume"`
	Share        types.String  `tfsdk:"share"`
	LimitMB      types.Int64   `tfsdk:"limit_mb"`
	GroupLimitMB types.Int64   `tfsdk:"group_limit_mb"`
	UsedMB       types.Float64 `tfsdk:"used_mb"`
	QuotaStatus  types.String  `tfsdk:"quota_status"`
}

func (d *quotaDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_quota_" + string(d.kind)
}

func (d *quotaDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	who := "local user"
	if d.kind == dsmquota.Group {
		who = "local group"
	}

	resp.Schema = schema.Schema{
		Description: fmt.Sprintf("Lists the quotas of one %s: one row per shared folder on a volume with shared-folder quotas. "+
			"A %s DSM does not have is an error.", who, who),
		Attributes: map[string]schema.Attribute{
			string(d.kind): schema.StringAttribute{Description: "Name of the " + who + ".", Required: true},
			"quotas": schema.ListNestedAttribute{
				Description: "Quotas, one per shared folder, in DSM's order.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"volume":   schema.StringAttribute{Description: "Volume of the shared folder.", Computed: true},
					"share":    schema.StringAttribute{Description: "Shared folder name.", Computed: true},
					"limit_mb": schema.Int64Attribute{Description: "Quota in MB; 0 means none.", Computed: true},
					"group_limit_mb": schema.Int64Attribute{
						Description: "For a user, the limit its groups' quotas give it, in MB, 0 for none; null for a group.",
						Computed:    true,
					},
					"used_mb": schema.Float64Attribute{
						Description: "For a user, the space it uses on the shared folder, in MB; null for a group.",
						Computed:    true,
					},
					"quota_status": schema.StringAttribute{Description: "Quota status of the volume: `v1`, `v2` or `incompatible`.", Computed: true},
				}},
			},
		},
	}
}

func (d *quotaDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *quotaDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var name types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(string(d.kind)), &name)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rows, err := dsmquota.Get(ctx, d.data.Client, d.kind, name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM quotas", err)
		return
	}

	out := make([]quotaRowModel, 0, len(rows))
	for _, r := range rows {
		out = append(out, quotaRowModel{
			Volume:       types.StringPointerValue(r.Volume),
			Share:        types.StringPointerValue(r.Share),
			LimitMB:      types.Int64PointerValue(r.LimitMB),
			GroupLimitMB: types.Int64PointerValue(r.GroupLimitMB),
			UsedMB:       types.Float64PointerValue(r.UsedMB),
			QuotaStatus:  types.StringPointerValue(r.QuotaStatus),
		})
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(string(d.kind)), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("quotas"), out)...)
}

package iscsi

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*iscsiTargetsDataSource)(nil)

// NewISCSITargetsDataSource returns the synology_iscsi_targets data source.
func NewISCSITargetsDataSource() datasource.DataSource {
	return &iscsiTargetsDataSource{}
}

type iscsiTargetsDataSource struct {
	data *kit.ProviderData
}

type iscsiTargetsDataSourceModel struct {
	Targets []iscsiTargetItemModel `tfsdk:"targets"`
}

type iscsiTargetItemModel struct {
	Name           types.String `tfsdk:"name"`
	TargetID       types.Int64  `tfsdk:"target_id"`
	IQN            types.String `tfsdk:"iqn"`
	Authentication types.String `tfsdk:"authentication"`
	CHAPUser       types.String `tfsdk:"chap_user"`
	MutualCHAPUser types.String `tfsdk:"mutual_chap_user"`
	Enabled        types.Bool   `tfsdk:"enabled"`
	Status         types.String `tfsdk:"status"`
	LUNUUIDs       types.List   `tfsdk:"lun_uuids"`
	Sessions       types.Int64  `tfsdk:"connected_sessions"`
}

func (d *iscsiTargetsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iscsi_targets"
}

func (d *iscsiTargetsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every iSCSI target (SAN Manager > iSCSI) with its authentication mode and the LUNs it presents. Read " +
			"only. CHAP passwords, which DSM returns, are left out. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"targets": schema.ListNestedAttribute{
				Description: "Targets, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":               schema.StringAttribute{Description: "Target name.", Computed: true},
						"target_id":          schema.Int64Attribute{Description: "DSM's id for the target.", Computed: true},
						"iqn":                schema.StringAttribute{Description: "iSCSI Qualified Name.", Computed: true},
						"authentication":     schema.StringAttribute{Description: "`none`, `chap` or `mutual_chap`.", Computed: true},
						"chap_user":          schema.StringAttribute{Description: "CHAP user name; null without CHAP.", Computed: true},
						"mutual_chap_user":   schema.StringAttribute{Description: "Mutual CHAP user name; null without mutual CHAP.", Computed: true},
						"enabled":            schema.BoolAttribute{Description: "Whether the target is enabled.", Computed: true},
						"status":             schema.StringAttribute{Description: "DSM's status, such as `online`.", Computed: true},
						"lun_uuids":          schema.ListAttribute{Description: "UUIDs of the LUNs the target presents, sorted.", Computed: true, ElementType: types.StringType},
						"connected_sessions": schema.Int64Attribute{Description: "Number of initiator sessions connected now.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *iscsiTargetsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

// authentication names a target's auth_type.
func authentication(t dsmiscsi.Target) types.String {
	if t.AuthType == nil {
		return types.StringNull()
	}

	switch *t.AuthType {
	case 0:
		return types.StringValue("none")
	case 1:
		return types.StringValue("chap")
	case 2:
		return types.StringValue("mutual_chap")
	default:
		return types.StringNull()
	}
}

func (d *iscsiTargetsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	targets, err := dsmiscsi.ListTargets(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI targets", err)
		return
	}

	state := iscsiTargetsDataSourceModel{Targets: make([]iscsiTargetItemModel, 0, len(targets))}

	for _, t := range targets {
		luns, diags := types.ListValueFrom(ctx, types.StringType, t.LUNs)
		resp.Diagnostics.Append(diags...)

		user, mutual := types.StringNull(), types.StringNull()
		if t.AuthType != nil && *t.AuthType >= 1 {
			user = types.StringPointerValue(t.User)
		}

		if t.AuthType != nil && *t.AuthType == 2 {
			mutual = types.StringPointerValue(t.MutualUser)
		}

		state.Targets = append(state.Targets, iscsiTargetItemModel{
			Name:           types.StringValue(t.Name),
			TargetID:       types.Int64Value(t.ID),
			IQN:            types.StringPointerValue(t.IQN),
			Authentication: authentication(t),
			CHAPUser:       user,
			MutualCHAPUser: mutual,
			Enabled:        types.BoolPointerValue(t.Enabled),
			Status:         types.StringPointerValue(t.Status),
			LUNUUIDs:       luns,
			Sessions:       types.Int64Value(int64(t.Sessions)),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

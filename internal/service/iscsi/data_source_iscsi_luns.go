package iscsi

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*iscsiLUNsDataSource)(nil)

// NewISCSILUNsDataSource returns the synology_iscsi_luns data source.
func NewISCSILUNsDataSource() datasource.DataSource {
	return &iscsiLUNsDataSource{}
}

type iscsiLUNsDataSource struct {
	data *kit.ProviderData
}

type iscsiLUNsDataSourceModel struct {
	LUNs []iscsiLUNItemModel `tfsdk:"luns"`
}

type iscsiLUNItemModel struct {
	Name           types.String `tfsdk:"name"`
	UUID           types.String `tfsdk:"uuid"`
	Description    types.String `tfsdk:"description"`
	Location       types.String `tfsdk:"location"`
	Type           types.String `tfsdk:"type"`
	Status         types.String `tfsdk:"status"`
	SizeBytes      types.Int64  `tfsdk:"size_bytes"`
	AllocatedBytes types.Int64  `tfsdk:"allocated_bytes"`
	Mapped         types.Bool   `tfsdk:"mapped"`
}

func (d *iscsiLUNsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iscsi_luns"
}

func (d *iscsiLUNsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every iSCSI LUN (SAN Manager > LUN), of every type. Read only. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"luns": schema.ListNestedAttribute{
				Description: "LUNs, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":            schema.StringAttribute{Description: "LUN name.", Computed: true},
						"uuid":            schema.StringAttribute{Description: "UUID DSM assigned.", Computed: true},
						"description":     schema.StringAttribute{Description: "Description.", Computed: true},
						"location":        schema.StringAttribute{Description: "Volume the LUN lives on, such as `/volume1`.", Computed: true},
						"type":            schema.StringAttribute{Description: "DSM's LUN type, such as `BLUN` (thin, on Btrfs) or `BLUN_THICK`.", Computed: true},
						"status":          schema.StringAttribute{Description: "DSM's status, such as `normal`, or `deleting` while DSM removes it.", Computed: true},
						"size_bytes":      schema.Int64Attribute{Description: "Size, in bytes.", Computed: true},
						"allocated_bytes": schema.Int64Attribute{Description: "Space the LUN takes on its volume, in bytes, where DSM reports it.", Computed: true},
						"mapped":          schema.BoolAttribute{Description: "Whether a target presents the LUN.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *iscsiLUNsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *iscsiLUNsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	luns, err := dsmiscsi.ListLUNs(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI LUNs", err)
		return
	}

	state := iscsiLUNsDataSourceModel{LUNs: make([]iscsiLUNItemModel, 0, len(luns))}
	for _, l := range luns {
		state.LUNs = append(state.LUNs, iscsiLUNItemModel{
			Name:           types.StringValue(l.Name),
			UUID:           types.StringValue(l.UUID),
			Description:    types.StringPointerValue(l.Description),
			Location:       types.StringPointerValue(l.Location),
			Type:           types.StringPointerValue(l.Type),
			Status:         types.StringPointerValue(l.Status),
			SizeBytes:      types.Int64PointerValue(l.Size),
			AllocatedBytes: types.Int64PointerValue(l.AllocatedSize),
			Mapped:         types.BoolPointerValue(l.Mapped),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

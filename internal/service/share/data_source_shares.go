package share

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*sharesDataSource)(nil)

// NewSharesDataSource returns the synology_shares data source.
func NewSharesDataSource() datasource.DataSource {
	return &sharesDataSource{}
}

type sharesDataSource struct {
	data *kit.ProviderData
}

type sharesDataSourceModel struct {
	Shares []shareItemModel `tfsdk:"shares"`
}

// shareItemModel is one shared folder as synology_shares and synology_share
// report it.
type shareItemModel struct {
	Name                types.String  `tfsdk:"name"`
	Volume              types.String  `tfsdk:"volume"`
	Description         types.String  `tfsdk:"description"`
	UUID                types.String  `tfsdk:"uuid"`
	Hidden              types.Bool    `tfsdk:"hidden"`
	RecycleBin          types.Bool    `tfsdk:"recycle_bin"`
	RecycleBinAdminOnly types.Bool    `tfsdk:"recycle_bin_admin_only"`
	HideUnreadable      types.Bool    `tfsdk:"hide_unreadable"`
	CopyOnWrite         types.Bool    `tfsdk:"copy_on_write"`
	Compression         types.Bool    `tfsdk:"compression"`
	QuotaMB             types.Int64   `tfsdk:"quota_mb"`
	QuotaUsedMB         types.Float64 `tfsdk:"quota_used_mb"`
	QuotaStatus         types.String  `tfsdk:"quota_status"`
	Encrypted           types.Bool    `tfsdk:"encrypted"`
	ACLMode             types.Bool    `tfsdk:"acl_mode"`
	WormMode            types.String  `tfsdk:"worm_mode"`
	Missing             types.Bool    `tfsdk:"missing"`
	Offline             types.Bool    `tfsdk:"offline"`
	ColdStorage         types.Bool    `tfsdk:"cold_storage"`
	Moving              types.Bool    `tfsdk:"moving"`
}

// shareItemAttributes are the computed attributes of shareItemModel; the
// one-share data source makes name required.
func shareItemAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"name":                   schema.StringAttribute{Description: "Shared folder name.", Computed: true},
		"volume":                 schema.StringAttribute{Description: "Volume the shared folder lives on, such as `/volume1`.", Computed: true},
		"description":            schema.StringAttribute{Description: "Description.", Computed: true},
		"uuid":                   schema.StringAttribute{Description: "DSM's identifier for the shared folder; null for a shared folder DSM lists as missing without one.", Computed: true},
		"hidden":                 schema.BoolAttribute{Description: "Hidden in My Network Places.", Computed: true},
		"recycle_bin":            schema.BoolAttribute{Description: "Recycle bin enabled.", Computed: true},
		"recycle_bin_admin_only": schema.BoolAttribute{Description: "Recycle bin restricted to administrators.", Computed: true},
		"hide_unreadable":        schema.BoolAttribute{Description: "Subfolders and files hidden from users without permission to read them.", Computed: true},
		"copy_on_write":          schema.BoolAttribute{Description: "Data checksum and copy-on-write enabled (btrfs).", Computed: true},
		"compression":            schema.BoolAttribute{Description: "File compression enabled (btrfs).", Computed: true},
		"quota_mb":               schema.Int64Attribute{Description: "Shared-folder quota in MB; 0 means none.", Computed: true},
		"quota_used_mb":          schema.Float64Attribute{Description: "Space the shared folder uses, in MB, as DSM counts it for the quota.", Computed: true},
		"quota_status":           schema.StringAttribute{Description: "DSM's quota status: `v1`, `v2`, `updating` while DSM recalculates, or `incompatible`.", Computed: true},
		"encrypted":              schema.BoolAttribute{Description: "The shared folder is encrypted.", Computed: true},
		"acl_mode":               schema.BoolAttribute{Description: "The shared folder uses Windows ACL permissions, as every shared folder created on DSM 7 does.", Computed: true},
		"worm_mode":              schema.StringAttribute{Description: "WORM (immutable) mode: `normal` for an ordinary shared folder, `enterprise` or `compliance` for a WORM one.", Computed: true},
		"missing":                schema.BoolAttribute{Description: "DSM lists the shared folder as missing, for example on a volume that is gone.", Computed: true},
		"offline":                schema.BoolAttribute{Description: "DSM lists the shared folder as offline, for example on an external device that is not attached.", Computed: true},
		"cold_storage":           schema.BoolAttribute{Description: "The shared folder is on cold storage.", Computed: true},
		"moving":                 schema.BoolAttribute{Description: "DSM is moving the shared folder to another volume.", Computed: true},
	}
}

func shareItem(s dsmshare.Share) shareItemModel {
	var encrypted types.Bool
	if s.Encryption != nil {
		encrypted = types.BoolValue(*s.Encryption != 0)
	} else {
		encrypted = types.BoolNull()
	}

	return shareItemModel{
		Name:                types.StringPointerValue(s.Name),
		Volume:              types.StringPointerValue(s.Volume),
		Description:         types.StringPointerValue(s.Description),
		UUID:                types.StringPointerValue(s.UUID),
		Hidden:              types.BoolPointerValue(s.Hidden),
		RecycleBin:          types.BoolPointerValue(s.RecycleBin),
		RecycleBinAdminOnly: types.BoolPointerValue(s.RecycleBinAdminOnly),
		HideUnreadable:      types.BoolPointerValue(s.HideUnreadable),
		CopyOnWrite:         types.BoolPointerValue(s.CopyOnWrite),
		Compression:         types.BoolPointerValue(s.Compression),
		QuotaMB:             types.Int64PointerValue(s.QuotaMB),
		QuotaUsedMB:         types.Float64PointerValue(s.QuotaUsedMB),
		QuotaStatus:         types.StringPointerValue(s.QuotaStatus),
		Encrypted:           encrypted,
		ACLMode:             types.BoolPointerValue(s.ACLMode),
		WormMode:            types.StringPointerValue(s.WormMode),
		Missing:             types.BoolPointerValue(s.Missing),
		Offline:             types.BoolPointerValue(s.Offline),
		ColdStorage:         types.BoolPointerValue(s.ColdStorage),
		Moving:              types.BoolPointerValue(s.Moving),
	}
}

func (d *sharesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_shares"
}

func (d *sharesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every shared folder, including ones DSM lists as missing, offline, on cold storage or WORM. A field DSM does " +
			"not return is null.",
		Attributes: map[string]schema.Attribute{
			"shares": schema.ListNestedAttribute{
				Description:  "Shared folders, sorted by name.",
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: shareItemAttributes()},
			},
		},
	}
}

func (d *sharesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *sharesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	shares, err := dsmshare.ListAll(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folders", err)
		return
	}

	state := sharesDataSourceModel{Shares: make([]shareItemModel, 0, len(shares))}
	for _, s := range shares {
		state.Shares = append(state.Shares, shareItem(s))
	}

	slices.SortFunc(state.Shares, func(a, b shareItemModel) int { return strings.Compare(a.Name.ValueString(), b.Name.ValueString()) })

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

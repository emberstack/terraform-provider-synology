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

var _ datasource.DataSourceWithConfigure = (*shareSnapshotsDataSource)(nil)

// NewShareSnapshotsDataSource returns the synology_share_snapshots data
// source.
func NewShareSnapshotsDataSource() datasource.DataSource {
	return &shareSnapshotsDataSource{}
}

type shareSnapshotsDataSource struct {
	data *kit.ProviderData
}

type shareSnapshotsDataSourceModel struct {
	Share           types.String    `tfsdk:"share"`
	BrowsingEnabled types.Bool      `tfsdk:"browsing_enabled"`
	LocalTimeFormat types.Bool      `tfsdk:"local_time_format"`
	Snapshots       []snapshotModel `tfsdk:"snapshots"`
}

type snapshotModel struct {
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Locked      types.Bool   `tfsdk:"locked"`
	Scheduled   types.Bool   `tfsdk:"scheduled"`
}

func (d *shareSnapshotsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_snapshots"
}

func (d *shareSnapshotsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the btrfs snapshots of one shared folder (Snapshot Replication, or Control Panel > Shared Folder), hidden " +
			"ones left out, with the folder's snapshot settings. A shared folder DSM does not list is an error.",
		Attributes: map[string]schema.Attribute{
			"share":             schema.StringAttribute{Description: "Shared folder name.", Required: true},
			"browsing_enabled":  schema.BoolAttribute{Description: "Snapshots are visible in the shared folder's `#snapshot` folder.", Computed: true},
			"local_time_format": schema.BoolAttribute{Description: "Snapshots are named in local time instead of GMT.", Computed: true},
			"snapshots": schema.ListNestedAttribute{
				Description: "Snapshots, newest first.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"name":        schema.StringAttribute{Description: "The snapshot's name, its time as DSM writes it, such as `GMT+01-2026.12.05-10.00.00`.", Computed: true},
					"description": schema.StringAttribute{Description: "Description.", Computed: true},
					"locked":      schema.BoolAttribute{Description: "Locked: retention policies do not delete it.", Computed: true},
					"scheduled":   schema.BoolAttribute{Description: "Taken by a snapshot schedule.", Computed: true},
				}},
			},
		},
	}
}

func (d *shareSnapshotsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *shareSnapshotsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state shareSnapshotsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c, share := d.data.Client, state.Share.ValueString()

	snapshots, err := dsmshare.Snapshots(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared-folder snapshots", err)
		return
	}

	conf, err := dsmshare.SnapshotSettings(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared-folder snapshot settings", err)
		return
	}

	state.BrowsingEnabled = types.BoolPointerValue(conf.Browsing)
	state.LocalTimeFormat = types.BoolPointerValue(conf.LocalTime)
	state.Snapshots = make([]snapshotModel, 0, len(snapshots))

	for _, s := range snapshots {
		state.Snapshots = append(state.Snapshots, snapshotModel{
			Name:        types.StringPointerValue(s.Time),
			Description: types.StringPointerValue(s.Description),
			Locked:      types.BoolPointerValue(s.Locked),
			Scheduled:   types.BoolPointerValue(s.Scheduled),
		})
	}

	// Names carry the time with a zone prefix; within one zone the names
	// sort by time, which is all one shared folder uses.
	slices.SortFunc(state.Snapshots, func(a, b snapshotModel) int { return -strings.Compare(a.Name.ValueString(), b.Name.ValueString()) })

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

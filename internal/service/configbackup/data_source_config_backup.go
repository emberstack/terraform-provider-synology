// Package configbackup holds synology_config_backup: the state of the
// automatic configuration backup to a Synology account.
package configbackup

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmconfigbackup "github.com/emberstack/terraform-provider-synology/internal/dsm/configbackup"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's data source with the provider.
var Family = kit.Family{
	DataSources: []func() datasource.DataSource{NewConfigBackupDataSource},
}

var _ datasource.DataSourceWithConfigure = (*configBackupDataSource)(nil)

// NewConfigBackupDataSource returns the synology_config_backup data source.
func NewConfigBackupDataSource() datasource.DataSource {
	return &configBackupDataSource{}
}

type configBackupDataSource struct {
	data *kit.ProviderData
}

type configBackupModel struct {
	Enabled          types.Bool   `tfsdk:"enabled"`
	EncryptionMethod types.String `tfsdk:"encryption_method"`
	LastStatus       types.String `tfsdk:"last_status"`
	LastCheckTime    types.String `tfsdk:"last_check_time"`
	LastSuccessTime  types.String `tfsdk:"last_success_time"`
	FailReasonCode   types.Int64  `tfsdk:"fail_reason_code"`
}

func (d *configBackupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_config_backup"
}

func (d *configBackupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The state of DSM's automatic configuration backup to a Synology account (Control Panel > Update & Restore > " +
			"Configuration Backup). Read only: the provider never changes the backup, and never reads its account or password. " +
			"A field DSM does not return, such as the times before a first backup, is null.",
		Attributes: map[string]schema.Attribute{
			"enabled":           schema.BoolAttribute{Description: "Whether DSM backs its configuration up to the Synology account automatically.", Computed: true},
			"encryption_method": schema.StringAttribute{Description: "How the backup is encrypted, as DSM names it, such as `manual`.", Computed: true},
			"last_status":       schema.StringAttribute{Description: "The outcome of the last backup, as DSM names it; `none` before the first.", Computed: true},
			"last_check_time":   schema.StringAttribute{Description: "When DSM last checked whether a backup was due, in RFC 3339.", Computed: true},
			"last_success_time": schema.StringAttribute{Description: "When the last backup succeeded, in RFC 3339.", Computed: true},
			"fail_reason_code":  schema.Int64Attribute{Description: "DSM's code for why the last backup failed.", Computed: true},
		},
	}
}

func (d *configBackupDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

// epoch turns DSM's epoch seconds into RFC 3339; 0 and absent are null.
func epoch(p *int64) types.String {
	if p == nil || *p <= 0 {
		return types.StringNull()
	}

	return types.StringValue(time.Unix(*p, 0).UTC().Format(time.RFC3339))
}

func (d *configBackupDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	s, err := dsmconfigbackup.Get(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM configuration backup", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, configBackupModel{
		Enabled:          types.BoolPointerValue(s.Enabled),
		EncryptionMethod: types.StringPointerValue(s.EncryptionMethod),
		LastStatus:       types.StringPointerValue(s.LastStatus),
		LastCheckTime:    epoch(s.LastCheckTime),
		LastSuccessTime:  epoch(s.LastSuccessTime),
		FailReasonCode:   types.Int64PointerValue(s.FailReasonCode),
	})...)
}

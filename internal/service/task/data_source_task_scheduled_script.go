package task

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*taskScheduledScriptDataSource)(nil)

// scriptNote ends the description of both singular data sources.
const scriptNote = " The script is read in plain text and lands in state: a script that embeds a secret should be managed with the " +
	"resource's `script_wo` and read with `synology_tasks` instead."

// NewTaskScheduledScriptDataSource returns the synology_task_scheduled_script
// data source.
func NewTaskScheduledScriptDataSource() datasource.DataSource {
	return &taskScheduledScriptDataSource{}
}

type taskScheduledScriptDataSource struct {
	data *kit.ProviderData
}

type taskScheduledScriptDataSourceModel struct {
	ID           types.Int64  `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Owner        types.String `tfsdk:"owner"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	Script       types.String `tfsdk:"script"`
	Schedule     types.Object `tfsdk:"schedule"`
	Notification types.Object `tfsdk:"notification"`
}

func (d *taskScheduledScriptDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_task_scheduled_script"
}

func (d *taskScheduledScriptDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads one scheduled user-defined script task by DSM's id, with the attributes of `synology_task_scheduled_script`." + scriptNote,
		Attributes: map[string]schema.Attribute{
			"id":      schema.Int64Attribute{Description: "DSM's id of the task, as `synology_tasks` lists it.", Required: true},
			"name":    schema.StringAttribute{Description: "Task name.", Computed: true},
			"owner":   schema.StringAttribute{Description: "Account the script runs as, or `root`.", Computed: true},
			"enabled": schema.BoolAttribute{Description: "Whether the task runs on its schedule.", Computed: true},
			"script":  schema.StringAttribute{Description: "The script.", Computed: true},
			"schedule": schema.SingleNestedAttribute{
				Description: "When the task runs, as in `synology_task_scheduled_script`.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"frequency":            schema.StringAttribute{Description: "`daily`, `weekly`, `monthly` or `date`.", Computed: true},
					"days_of_week":         schema.SetAttribute{Description: "Days of a weekly or monthly schedule.", Computed: true, ElementType: types.StringType},
					"weeks_of_month":       schema.SetAttribute{Description: "Weeks of a monthly schedule.", Computed: true, ElementType: types.StringType},
					"date":                 schema.StringAttribute{Description: "First run of a `date` schedule, `YYYY-MM-DD`.", Computed: true},
					"date_repeat":          schema.StringAttribute{Description: "How a `date` schedule repeats; `none` otherwise.", Computed: true},
					"hour":                 schema.Int64Attribute{Description: "Hour of the first run.", Computed: true},
					"minute":               schema.Int64Attribute{Description: "Minute of the first run.", Computed: true},
					"repeat_every_minutes": schema.Int64Attribute{Description: "Minutes between repeats; 0 for none.", Computed: true},
					"repeat_every_hours":   schema.Int64Attribute{Description: "Hours between repeats; 0 for none.", Computed: true},
					"repeat_until_hour":    schema.Int64Attribute{Description: "Last hour a repeat runs in; null without a repeat.", Computed: true},
				},
			},
			"notification": schema.SingleNestedAttribute{
				Description: "Mail DSM sends after a run; null when it sends none.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"emails":        schema.ListAttribute{Description: "Addresses notified.", Computed: true, ElementType: types.StringType},
					"only_on_error": schema.BoolAttribute{Description: "Whether mail goes out only after a failed run.", Computed: true},
				},
			},
		},
	}
}

func (d *taskScheduledScriptDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *taskScheduledScriptDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config taskScheduledScriptDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := config.ID.ValueInt64()

	o, found, err := readScheduled(ctx, d.data.Client, id)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM scheduled task", err)
		return
	case !found:
		resp.Diagnostics.AddAttributeError(path.Root("id"), "No such scheduled task", fmt.Sprintf("DSM has no scheduled task with id %d.", id))
		return
	case o.task.Type != dsmtask.TypeScript:
		resp.Diagnostics.AddAttributeError(path.Root("id"), "Not a script task",
			fmt.Sprintf("DSM's task with id %d is of type %q, not a user-defined script.", id, o.task.Type))

		return
	case o.task.Schedule == nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM scheduled task", o.task.ScheduleErr)
		return
	}

	t := o.task

	schedule, diags := scheduleValue(*t.Schedule)
	resp.Diagnostics.Append(diags...)

	notify, diags := notificationValue(t.Notify != nil && *t.Notify, dsm.Deref(t.NotifyMail), t.NotifyOnError != nil && *t.NotifyOnError)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, taskScheduledScriptDataSourceModel{
		ID:           types.Int64Value(t.ID),
		Name:         types.StringValue(t.Name),
		Owner:        types.StringValue(t.Owner),
		Enabled:      types.BoolValue(t.Enabled),
		Script:       types.StringPointerValue(t.Script),
		Schedule:     schedule,
		Notification: notify,
	})...)
}

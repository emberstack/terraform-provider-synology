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

var _ datasource.DataSourceWithConfigure = (*taskTriggeredScriptDataSource)(nil)

// NewTaskTriggeredScriptDataSource returns the synology_task_triggered_script
// data source.
func NewTaskTriggeredScriptDataSource() datasource.DataSource {
	return &taskTriggeredScriptDataSource{}
}

type taskTriggeredScriptDataSource struct {
	data *kit.ProviderData
}

type taskTriggeredScriptDataSourceModel struct {
	Name           types.String `tfsdk:"name"`
	Owner          types.String `tfsdk:"owner"`
	Event          types.String `tfsdk:"event"`
	Enabled        types.Bool   `tfsdk:"enabled"`
	DependsOnTasks types.List   `tfsdk:"depends_on_tasks"`
	Script         types.String `tfsdk:"script"`
	Notification   types.Object `tfsdk:"notification"`
}

func (d *taskTriggeredScriptDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_task_triggered_script"
}

func (d *taskTriggeredScriptDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads one task triggered by boot or shutdown by its name, with the attributes of `synology_task_triggered_script`." + scriptNote,
		Attributes: map[string]schema.Attribute{
			"name":    schema.StringAttribute{Description: "Task name.", Required: true},
			"owner":   schema.StringAttribute{Description: "Account the script runs as, or `root`.", Computed: true},
			"event":   schema.StringAttribute{Description: "Event that runs the task, such as `bootup` or `shutdown`.", Computed: true},
			"enabled": schema.BoolAttribute{Description: "Whether the event runs the task.", Computed: true},
			"depends_on_tasks": schema.ListAttribute{
				Description: "Triggered tasks that run before this one, in order; null for none.",
				Computed:    true,
				ElementType: types.StringType,
			},
			"script": schema.StringAttribute{Description: "The script; DSM's operation, whatever the task's operation type.", Computed: true},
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

func (d *taskTriggeredScriptDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *taskTriggeredScriptDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config taskTriggeredScriptDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := config.Name.ValueString()

	t, found, err := dsmtask.FindTriggered(ctx, d.data.Client, name)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM triggered task", err)
		return
	case !found:
		resp.Diagnostics.AddAttributeError(path.Root("name"), "No such triggered task", fmt.Sprintf("DSM has no triggered task named %q.", name))
		return
	}

	notify, diags := notificationValue(t.Notify != nil && *t.Notify, dsm.Deref(t.NotifyMail), t.NotifyOnError != nil && *t.NotifyOnError)
	resp.Diagnostics.Append(diags...)

	depends := types.ListNull(types.StringType)
	if len(t.DependsOn) > 0 {
		list, diags := types.ListValueFrom(ctx, types.StringType, t.DependsOn)
		resp.Diagnostics.Append(diags...)

		depends = list
	}

	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, taskTriggeredScriptDataSourceModel{
		Name:           types.StringValue(t.Name),
		Owner:          types.StringValue(t.Owner),
		Event:          types.StringValue(t.Event),
		Enabled:        types.BoolValue(t.Enabled),
		DependsOnTasks: depends,
		Script:         types.StringValue(t.Script),
		Notification:   notify,
	})...)
}

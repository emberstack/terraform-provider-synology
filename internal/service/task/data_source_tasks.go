package task

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*tasksDataSource)(nil)

// NewTasksDataSource returns the synology_tasks data source.
func NewTasksDataSource() datasource.DataSource {
	return &tasksDataSource{}
}

type tasksDataSource struct {
	data *kit.ProviderData
}

type tasksDataSourceModel struct {
	Tasks []tasksItemModel `tfsdk:"tasks"`
}

type tasksItemModel struct {
	ID              types.Int64  `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Type            types.String `tfsdk:"type"`
	Owner           types.String `tfsdk:"owner"`
	Enabled         types.Bool   `tfsdk:"enabled"`
	Event           types.String `tfsdk:"event"`
	NextTriggerTime types.String `tfsdk:"next_trigger_time"`
	Action          types.String `tfsdk:"action"`
	CanRun          types.Bool   `tfsdk:"can_run"`
	CanEdit         types.Bool   `tfsdk:"can_edit"`
	CanDelete       types.Bool   `tfsdk:"can_delete"`
}

func (d *tasksDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_tasks"
}

func (d *tasksDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every task in Control Panel > Task Scheduler: scheduled tasks of every kind (user-defined scripts, " +
			"recycle-bin emptying, beeps, ...) and tasks triggered by boot or shutdown. Scripts are left out. A field DSM does " +
			"not return is null.",
		Attributes: map[string]schema.Attribute{
			"tasks": schema.ListNestedAttribute{
				Description: "Tasks, sorted by type, name and id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.Int64Attribute{
							Description: "DSM's id of a scheduled task, which `synology_task_scheduled_script` imports and " +
								"`synology_task_run` runs by. Null for a triggered task: DSM numbers those anew on every list.",
							Computed: true,
						},
						"name": schema.StringAttribute{Description: "Task name. Scheduled tasks may share one.", Computed: true},
						"type": schema.StringAttribute{
							Description: "Kind of task, as DSM names it: `script` for a scheduled user-defined script, `event_script` " +
								"for a triggered one, or another kind such as `recycle` or `beep`.",
							Computed: true,
						},
						"owner":   schema.StringAttribute{Description: "Account the task runs as.", Computed: true},
						"enabled": schema.BoolAttribute{Description: "Whether the task runs on its schedule or event.", Computed: true},
						"event": schema.StringAttribute{
							Description: "Event of a triggered task, such as `bootup` or `shutdown`; null for a scheduled task.",
							Computed:    true,
						},
						"next_trigger_time": schema.StringAttribute{
							Description: "When a scheduled task runs next, in DSM's time as `YYYY-MM-DD HH:MM`; for a triggered task, its event.",
							Computed:    true,
						},
						"action": schema.StringAttribute{
							Description: "DSM's summary of what a task of another kind does, such as emptying a recycle bin. Null for a " +
								"scheduled script, whose summary quotes the script.",
							Computed: true,
						},
						"can_run":    schema.BoolAttribute{Description: "Whether the signed-in account may run the task.", Computed: true},
						"can_edit":   schema.BoolAttribute{Description: "Whether the signed-in account may change the task.", Computed: true},
						"can_delete": schema.BoolAttribute{Description: "Whether the signed-in account may delete the task.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *tasksDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *tasksDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	c := d.data.Client

	tasks, err := dsmtask.List(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM tasks", err)
		return
	}

	events := map[string]string{}

	for _, t := range tasks {
		if t.Triggered() {
			triggered, err := dsmtask.ListTriggered(ctx, c)
			if err != nil {
				kit.AddError(&resp.Diagnostics, "Reading DSM triggered tasks", err)
				return
			}

			for _, e := range triggered {
				events[e.Name] = e.Event
			}

			break
		}
	}

	state := tasksDataSourceModel{Tasks: make([]tasksItemModel, 0, len(tasks))}

	for _, t := range tasks {
		item := tasksItemModel{
			ID:              types.Int64PointerValue(t.ID),
			Name:            types.StringValue(t.Name),
			Type:            types.StringValue(t.Type),
			Owner:           types.StringPointerValue(t.Owner),
			Enabled:         types.BoolPointerValue(t.Enabled),
			Event:           types.StringNull(),
			NextTriggerTime: types.StringPointerValue(t.NextTriggerTime),
			Action:          types.StringPointerValue(t.Action),
			CanRun:          types.BoolPointerValue(t.CanRun),
			CanEdit:         types.BoolPointerValue(t.CanEdit),
			CanDelete:       types.BoolPointerValue(t.CanDelete),
		}

		// DSM's summary of a script task quotes the script.
		if t.Type == dsmtask.TypeScript {
			item.Action = types.StringNull()
		}

		if t.Triggered() {
			item.ID = types.Int64Null()

			if e, ok := events[t.Name]; ok {
				item.Event = types.StringValue(e)
			}
		}

		state.Tasks = append(state.Tasks, item)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

package task

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/action/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const defaultRunTimeout = 10 * time.Minute

var (
	_ action.ActionWithConfigure      = (*taskRunAction)(nil)
	_ action.ActionWithModifyPlan     = (*taskRunAction)(nil)
	_ action.ActionWithValidateConfig = (*taskRunAction)(nil)
)

// NewTaskRunAction returns the synology_task_run action.
func NewTaskRunAction() action.Action {
	return &taskRunAction{}
}

type taskRunAction struct {
	data *kit.ProviderData
	// poll is the wait between history reads; tests shorten it.
	poll []time.Duration
}

type taskRunActionModel struct {
	ScheduledTaskID   types.Int64    `tfsdk:"scheduled_task_id"`
	TriggeredTaskName types.String   `tfsdk:"triggered_task_name"`
	Wait              types.Bool     `tfsdk:"wait"`
	FailOnError       types.Bool     `tfsdk:"fail_on_error"`
	Timeouts          timeouts.Value `tfsdk:"timeouts"`
}

func (a *taskRunAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_task_run"
}

func (a *taskRunAction) Schema(ctx context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Runs a Task Scheduler task now, as its Run button does, and by default waits for the run to end. A scheduled " +
			"task runs also when it is disabled; a triggered task runs its script only, without a boot or shutdown. Needs " +
			"`allow_script_tasks` in the provider configuration, and for a task owned by `root` also `allow_root_tasks`. A run is " +
			"sent once: when DSM's answer is lost, the task's history decides whether it started.",
		Attributes: map[string]schema.Attribute{
			"scheduled_task_id": schema.Int64Attribute{
				Description: "DSM's id of the scheduled task to run, such as `synology_task_scheduled_script.this.id`. Exactly one " +
					"of `scheduled_task_id` and `triggered_task_name` is required.",
				Optional: true,
			},
			"triggered_task_name": schema.StringAttribute{
				Description: "Name of the triggered task to run, such as `synology_task_triggered_script.this.name`.",
				Optional:    true,
			},
			"wait": schema.BoolAttribute{
				Description: "Wait until the run ends, and report how. Defaults to `true`. Without it, the action ends once DSM started the run.",
				Optional:    true,
			},
			"fail_on_error": schema.BoolAttribute{
				Description: "With `wait`, fail when the script ends with an exit code other than 0 or is stopped. Defaults to `true`.",
				Optional:    true,
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.BlockWithOpts(ctx, timeouts.Opts{
				InvokeDescription: "How long to wait for the run to start and, with `wait`, to end, as a Go duration such as `30m`. Defaults to `10m`.",
			}),
		},
	}
}

func (a *taskRunAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	a.data = data
}

func (a *taskRunAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var config taskRunActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.ScheduledTaskID.IsUnknown() || config.TriggeredTaskName.IsUnknown() {
		return
	}

	if config.ScheduledTaskID.IsNull() == config.TriggeredTaskName.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("scheduled_task_id"), "Which task to run",
			"Set exactly one of scheduled_task_id and triggered_task_name.")
	}
}

func (a *taskRunAction) ModifyPlan(_ context.Context, _ action.ModifyPlanRequest, resp *action.ModifyPlanResponse) {
	// Whether the task is root's is known only once DSM is read, when the
	// action runs.
	resp.Diagnostics.Append(gate(a.data, "Running a task", false)...)
}

func (a *taskRunAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config taskRunActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := config.Timeouts.Invoke(ctx, defaultRunTimeout)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var target runTarget

	if !config.ScheduledTaskID.IsNull() {
		target, diags = a.scheduled(ctx, config.ScheduledTaskID.ValueInt64())
	} else {
		target, diags = a.triggered(ctx, config.TriggeredTaskName.ValueString())
	}

	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	if resp.Diagnostics.Append(gate(a.data, "Running "+target.label, target.root)...); resp.Diagnostics.HasError() {
		return
	}

	before, err := target.history(ctx)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading the history of "+target.label, err)
		return
	}

	seen := map[string]bool{}
	for _, r := range before {
		seen[r.ID] = true
	}

	runErr := target.run(ctx)
	if runErr != nil && !client.OutcomeUnknown(runErr) {
		kit.AddError(&resp.Diagnostics, "Running "+target.label, runErr)
		return
	}

	wait := config.Wait.IsNull() || config.Wait.ValueBool()
	failOnError := config.FailOnError.IsNull() || config.FailOnError.ValueBool()

	if runErr == nil && !wait {
		resp.SendProgress(action.InvokeProgressEvent{Message: "DSM started " + target.label})
		return
	}

	// A lost reply is never followed by a second run: the history decides
	// whether this one started.
	var last *dsmtask.Run

	readErr := a.watch(ctx, func(ctx context.Context) (bool, error) {
		runs, err := target.history(ctx)
		if err != nil {
			return false, err
		}

		for i := range runs {
			if seen[runs[i].ID] {
				continue
			}

			if last == nil {
				resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("%s started at %s", target.label, runs[i].Start)})
			}

			last = &runs[i]

			return !wait || !runs[i].Running(), nil
		}

		return false, nil
	})

	switch {
	case last == nil:
		if runErr != nil {
			kit.AddError(&resp.Diagnostics, "Running "+target.label, runErr)
		}

		detail := fmt.Sprintf("No new run of %s appeared in its history within the timeout, so it may or may not have run. "+
			"Check its history in %s before running it again.", target.label, "Control Panel > Task Scheduler")
		if readErr != nil {
			kit.AddError(&resp.Diagnostics, "Reading the history of "+target.label, readErr)
		}

		resp.Diagnostics.AddError("The task's run did not show", detail)
	case runErr != nil:
		kit.AddWarning(&resp.Diagnostics, "DSM reported an error, but the task started", runErr)
	}

	if last == nil {
		return
	}

	switch {
	case last.Running() && wait:
		resp.Diagnostics.AddError("The task is still running",
			fmt.Sprintf("%s started at %s and had not ended when the timeout ran out. It keeps running on DSM; raise timeouts.invoke to wait longer.", target.label, last.Start))
	case last.Running():
	case last.Failed() && failOnError:
		resp.Diagnostics.AddError("The task's script failed", fmt.Sprintf("%s ran: %s.", target.label, last))
	default:
		resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("%s ran: %s", target.label, last)})
	}
}

// watch polls check every few seconds until it reports done or ctx ends.
func (a *taskRunAction) watch(ctx context.Context, check func(context.Context) (bool, error)) error {
	waits := a.poll
	if len(waits) == 0 {
		waits = []time.Duration{2 * time.Second, 2 * time.Second, 2 * time.Second, 5 * time.Second}
	}

	var lastErr error

	for attempt := 0; ; attempt++ {
		done, err := check(ctx)
		if done {
			return nil
		}

		if err != nil {
			if !client.Transient(err) {
				return err
			}

			lastErr = err
		}

		wait := waits[min(attempt, len(waits)-1)]

		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(wait):
		}
	}
}

// runTarget is the task an invocation runs.
type runTarget struct {
	label   string
	root    bool
	run     func(context.Context) error
	history func(context.Context) ([]dsmtask.Run, error)
}

func (a *taskRunAction) scheduled(ctx context.Context, id int64) (runTarget, diag.Diagnostics) {
	var diags diag.Diagnostics

	c := a.data.Client

	l, found, err := dsmtask.FindScheduled(ctx, c, id)

	switch {
	case err != nil:
		kit.AddError(&diags, "Reading DSM scheduled task", err)
		return runTarget{}, diags
	case !found:
		diags.AddAttributeError(path.Root("scheduled_task_id"), "No such scheduled task",
			fmt.Sprintf("DSM has no scheduled task with id %d.", id))

		return runTarget{}, diags
	case l.CanRun != nil && !*l.CanRun:
		diags.AddAttributeError(path.Root("scheduled_task_id"), "The task cannot be run",
			fmt.Sprintf("DSM does not let the provider's account run the scheduled task %q (id %d).", l.Name, id))

		return runTarget{}, diags
	}

	realOwner := dsmtask.RealOwnerOf(l)

	return runTarget{
		label: fmt.Sprintf("scheduled task %q (id %s)", l.Name, strconv.FormatInt(id, 10)),
		root:  l.Owner != nil && dsmtask.IsRoot(*l.Owner),
		run: func(ctx context.Context) error {
			return dsmtask.RunScheduled(ctx, c, id, realOwner)
		},
		history: func(ctx context.Context) ([]dsmtask.Run, error) {
			return dsmtask.ScheduledHistory(ctx, c, id)
		},
	}, diags
}

func (a *taskRunAction) triggered(ctx context.Context, name string) (runTarget, diag.Diagnostics) {
	var diags diag.Diagnostics

	c := a.data.Client

	t, found, err := dsmtask.FindTriggered(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(&diags, "Reading DSM triggered task", err)
		return runTarget{}, diags
	case !found:
		// DSM answers a run of a missing task with success.
		diags.AddAttributeError(path.Root("triggered_task_name"), "No such triggered task",
			fmt.Sprintf("DSM has no triggered task named %q.", name))

		return runTarget{}, diags
	}

	return runTarget{
		label: fmt.Sprintf("triggered task %q", name),
		root:  t.Root(),
		run: func(ctx context.Context) error {
			return dsmtask.RunTriggered(ctx, c, name)
		},
		history: func(ctx context.Context) ([]dsmtask.Run, error) {
			runs, err := dsmtask.TriggeredResults(ctx, c, name)
			// Results are oldest first; look at the newest first.
			slices.Reverse(runs)

			return runs, err
		},
	}, diags
}

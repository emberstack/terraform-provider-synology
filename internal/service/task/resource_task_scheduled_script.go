package task

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const scheduledKind = "scheduled task"

var (
	_ resource.ResourceWithConfigure      = (*taskScheduledScriptResource)(nil)
	_ resource.ResourceWithImportState    = (*taskScheduledScriptResource)(nil)
	_ resource.ResourceWithIdentity       = (*taskScheduledScriptResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*taskScheduledScriptResource)(nil)
	_ resource.ResourceWithValidateConfig = (*taskScheduledScriptResource)(nil)
)

// NewTaskScheduledScriptResource returns the synology_task_scheduled_script
// resource.
func NewTaskScheduledScriptResource() resource.Resource {
	return &taskScheduledScriptResource{}
}

type taskScheduledScriptResource struct {
	data *kit.ProviderData
}

type taskScheduledScriptResourceModel struct {
	ID              types.Int64  `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Owner           types.String `tfsdk:"owner"`
	Enabled         types.Bool   `tfsdk:"enabled"`
	Script          types.String `tfsdk:"script"`
	ScriptWO        types.String `tfsdk:"script_wo"`
	ScriptWOVersion types.Int64  `tfsdk:"script_wo_version"`
	Schedule        types.Object `tfsdk:"schedule"`
	Notification    types.Object `tfsdk:"notification"`
}

type taskScheduledScriptIdentityModel struct {
	ID types.Int64 `tfsdk:"id"`
}

func (r *taskScheduledScriptResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_task_scheduled_script"
}

func (r *taskScheduledScriptResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id": schema.Int64Attribute{
			Description:   "DSM's id of the task, which binds the resource to it: DSM does not keep task names unique.",
			Computed:      true,
			PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
		},
		"name": schema.StringAttribute{
			Description: "Task name. Renamed in place. Creating refuses a name a scheduled task already has (import that task instead), " +
				"although DSM itself allows duplicates.",
			Required: true,
		},
		"owner": schema.StringAttribute{
			Description: ownerDescription,
			Required:    true,
		},
		"enabled": schema.BoolAttribute{
			Description: "Whether the task runs on its schedule. Defaults to `true`.",
			Optional:    true,
			Computed:    true,
			Default:     booldefault.StaticBool(true),
		},
		"schedule":     scheduleAttribute(),
		"notification": notificationAttribute(),
	}
	scriptAttributes(attrs)
	attrs["script"] = withNote(attrs["script"], " DSM stores a `%` in it unchanged. The 8192-byte limit is there because DSM "+
		"acknowledged a 20000-character script and then lost the task.")

	resp.Schema = schema.Schema{
		Description: "A scheduled task that runs a user-defined script (Control Panel > Task Scheduler > Create > Scheduled Task > " +
			"User-defined script). Creating, changing and running such a task needs `allow_script_tasks` in the provider " +
			"configuration, and a task owned by `root` also `allow_root_tasks`. The task is bound to DSM's id: a task deleted in DSM " +
			"is created again. DSM gives a new task the id of a deleted one, so a task under the id with another name or of another " +
			"kind, a task renamed in DSM included, is refused as replaced outside Terraform and never changed or deleted: a task " +
			"renamed in DSM must be renamed back. After a rename by Terraform that DSM did not confirm, the next refresh takes the " +
			"name DSM shows. Destroying deletes the task; it holds no data.",
		Attributes: attrs,
	}
}

func (r *taskScheduledScriptResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.Int64Attribute{
				Description:       "DSM's id of the task.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *taskScheduledScriptResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *taskScheduledScriptResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config taskScheduledScriptResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(checkScript(config.Script, config.ScriptWO, config.ScriptWOVersion)...)
	resp.Diagnostics.Append(checkSchedule(ctx, config.Schedule)...)
	resp.Diagnostics.Append(checkNotification(ctx, config.Notification)...)
	resp.Diagnostics.Append(checkOwner(config.Owner)...)

	if !config.Name.IsNull() && !config.Name.IsUnknown() && strings.TrimSpace(config.Name.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Invalid task name", "A task name must not be empty.")
	}
}

func (r *taskScheduledScriptResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	var plan, state taskScheduledScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}

	if resp.Diagnostics.HasError() {
		return
	}

	root := dsmtask.IsRoot(plan.Owner.ValueString()) || dsmtask.IsRoot(state.Owner.ValueString())
	resp.Diagnostics.Append(gate(r.data, "This scheduled task", root)...)

	if dsmtask.IsRoot(plan.Owner.ValueString()) {
		rootWarning(&resp.Diagnostics, plan.Name.ValueString())
	}
}

// spec builds what a write sends from the plan.
func (r *taskScheduledScriptResource) spec(ctx context.Context, plan taskScheduledScriptResourceModel, script string) (dsmtask.ScheduledSpec, diag.Diagnostics) {
	schedule, _, diags := scheduleFrom(ctx, plan.Schedule)

	n, d := readNotification(ctx, plan.Notification)
	diags.Append(d...)

	return dsmtask.ScheduledSpec{
		Name:          plan.Name.ValueString(),
		Owner:         plan.Owner.ValueString(),
		Enabled:       plan.Enabled.ValueBool(),
		Schedule:      schedule,
		Script:        script,
		Notify:        n.On,
		NotifyMail:    n.Emails,
		NotifyOnError: n.OnlyOnError,
	}, diags
}

// shows reports whether DSM's task is what spec wrote.
func shows(got dsmtask.Scheduled, spec dsmtask.ScheduledSpec) bool {
	if got.Name != spec.Name || got.Owner != spec.Owner || got.Enabled != spec.Enabled || got.Type != dsmtask.TypeScript ||
		got.Schedule == nil || !got.Schedule.Equal(spec.Schedule) || got.Script == nil || *got.Script != spec.Script {
		return false
	}

	notify := got.Notify != nil && *got.Notify
	if notify != spec.Notify {
		return false
	}

	return !notify || (got.NotifyMail != nil && *got.NotifyMail == strings.Join(spec.NotifyMail, ",") &&
		got.NotifyOnError != nil && *got.NotifyOnError == spec.NotifyOnError)
}

// observed is a scheduled task read from DSM: its list entry and get.
type observed struct {
	listed dsmtask.Listed
	task   dsmtask.Scheduled
}

// read finds the task id and reads it. found is false when the complete list
// does not hold it.
func readScheduled(ctx context.Context, c *client.Client, id int64) (observed, bool, error) {
	l, found, err := dsmtask.FindScheduled(ctx, c, id)
	if err != nil || !found {
		return observed{}, found, err
	}

	t, err := dsmtask.GetScheduled(ctx, c, id, dsmtask.RealOwnerOf(l))
	if err != nil {
		return observed{}, false, err
	}

	return observed{listed: l, task: t}, true, nil
}

func (r *taskScheduledScriptResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan taskScheduledScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := plan.Name.ValueString()

	if resp.Diagnostics.Append(gate(r.data, "This scheduled task", dsmtask.IsRoot(plan.Owner.ValueString()))...); resp.Diagnostics.HasError() {
		return
	}

	script, diags := scriptToSend(ctx, req.Config, plan.Script, plan.ScriptWOVersion, types.Int64Null(), "", true)
	resp.Diagnostics.Append(diags...)

	spec, diags := r.spec(ctx, plan, script)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	before, err := dsmtask.List(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM tasks before create", err)
		return
	}

	known := map[int64]bool{}

	for _, t := range before {
		if t.ID != nil {
			known[*t.ID] = true
		}

		if t.Name == name && !t.Event() && t.ID != nil {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Scheduled task already exists",
				fmt.Sprintf("DSM already has a scheduled task named %q (id %d). The provider never adopts an existing task; import it with "+
					"an import block (id = %q) instead.", name, *t.ID, strconv.FormatInt(*t.ID, 10)))

			return
		}
	}

	id, err := dsmtask.CreateScheduled(ctx, c, spec)
	if err != nil {
		if !client.OutcomeUnknown(err) {
			kit.AddError(&resp.Diagnostics, "Creating DSM scheduled task", err)
			return
		}

		// The outcome is unknown: read instead of sending the create again.
		// Only a task that did not exist before, under this name, can be the
		// one this create made.
		if named, readErr := dsmtask.ScheduledNamed(ctx, c, name); readErr == nil {
			var fresh []dsmtask.Listed

			for _, t := range named {
				if !known[*t.ID] {
					fresh = append(fresh, t)
				}
			}

			if len(fresh) == 1 {
				if o, found, readErr := readScheduled(ctx, c, *fresh[0].ID); readErr == nil && found {
					r.setState(ctx, &resp.State, resp.Identity, o, !plan.Script.IsNull(), plan.ScriptWOVersion, &resp.Diagnostics)
					kit.LostReply(&resp.Diagnostics, scheduledKind, name, false)
				}
			}
		}

		kit.AddError(&resp.Diagnostics, "Creating DSM scheduled task", err)

		return
	}

	var created observed

	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		o, found, err := readScheduled(ctx, c, id)
		if found {
			created = o
		}

		return found && shows(o.task, spec), err
	})

	switch {
	case err != nil && created.task.Name == "":
		kit.AddError(&resp.Diagnostics, "Reading DSM scheduled task after create", err)
		createdUnsaved(&resp.Diagnostics, name, id)

		return
	case err != nil:
		// A read showed the task before reading failed: it is saved as
		// tainted, with the error.
		kit.AddError(&resp.Diagnostics, "Reading DSM scheduled task after create", err)
	case created.task.Name == "":
		resp.Diagnostics.AddError("DSM accepted the create, but the task did not appear",
			fmt.Sprintf("DSM answered the create of %q with id %d, but does not list it. Check Control Panel > Task Scheduler.", name, id))

		return
	}

	if !r.setState(ctx, &resp.State, resp.Identity, created, !plan.Script.IsNull(), plan.ScriptWOVersion, &resp.Diagnostics) {
		createdUnsaved(&resp.Diagnostics, name, id)
		return
	}

	if !converged && err == nil {
		kit.NotStored(&resp.Diagnostics, scheduledKind, "name, owner, schedule, script or notification", false)
	}
}

// createdUnsaved reports a task DSM created that is not in state: importing
// it by its id puts it under management.
func createdUnsaved(diags *diag.Diagnostics, name string, id int64) {
	diags.AddError("DSM scheduled task created, but not saved to state",
		fmt.Sprintf("DSM acknowledged creating the scheduled task %q with id %d, but it could not be read back, so it is not in state. "+
			"Import it with an import block (id = %q) once DSM answers again, or delete it in DSM.", name, id, strconv.FormatInt(id, 10)))
}

func (r *taskScheduledScriptResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state taskScheduledScriptResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	o, found, err := readScheduled(ctx, r.data.Client, state.ID.ValueInt64())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM scheduled task", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, taskScheduledScriptIdentityModel{ID: state.ID})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if detail := replacedDetail(state, o.listed, markers.RenamePending); detail != "" {
		resp.Diagnostics.AddError("Scheduled task was replaced outside Terraform", detail)
		return
	}

	if r.setState(ctx, &resp.State, resp.Identity, o, showsScript(state), state.ScriptWOVersion, &resp.Diagnostics) && markers.RenamePending {
		resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, kit.Markers{})...)
	}
}

func (r *taskScheduledScriptResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state taskScheduledScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	root := dsmtask.IsRoot(plan.Owner.ValueString()) || dsmtask.IsRoot(state.Owner.ValueString())
	if resp.Diagnostics.Append(gate(r.data, "This scheduled task", root)...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueInt64()

	current, found, err := readScheduled(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM scheduled task before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Scheduled task was deleted outside Terraform",
			fmt.Sprintf("DSM has no scheduled task with id %d any more. Refresh, and Terraform plans to create it again.", id))

		return
	}

	if detail := replacedDetail(state, current.listed, false); detail != "" {
		resp.Diagnostics.AddError("Scheduled task was replaced outside Terraform", detail+renameHint(markers))
		return
	}

	// DSM's owner counts too: the gate above saw only the names in state and
	// plan.
	if resp.Diagnostics.Append(gate(r.data, "This scheduled task", dsmtask.IsRoot(current.task.Owner))...); resp.Diagnostics.HasError() {
		return
	}

	script, diags := scriptToSend(ctx, req.Config, plan.Script, plan.ScriptWOVersion, state.ScriptWOVersion, deref(current.task.Script), false)
	resp.Diagnostics.Append(diags...)

	spec, diags := r.spec(ctx, plan, script)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	var updated observed

	writeErr := dsmtask.SetScheduled(ctx, c, id, dsmtask.RealOwnerOf(current.listed), spec)

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM scheduled task",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			o, found, err := readScheduled(ctx, c, id)
			if found {
				updated = o
			}

			return found && shows(o.task, spec), err
		},
		NotStored: "The task reads back differently from the configuration.",
	})

	saved := state.Name.ValueString()

	// A write-only script DSM did not show may still be applied later, so
	// until DSM shows it state keeps no script: a read never copies a
	// write-only script into state.
	pendingWriteOnly := plan.Script.IsNull() && mayHaveApplied(writeErr)

	switch {
	case updated.task.Name != "":
		// State takes the plan's script mode and version once DSM shows the
		// script sent; until then it keeps the prior version.
		show, version := showsScript(state) && !pendingWriteOnly, state.ScriptWOVersion
		if deref(updated.task.Script) == script {
			show, version = !plan.Script.IsNull(), plan.ScriptWOVersion
		}

		if r.setState(ctx, &resp.State, resp.Identity, updated, show, version, &resp.Diagnostics) {
			saved = updated.task.Name
		}
	case pendingWriteOnly && !state.Script.IsNull():
		state.Script = types.StringNull()
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}

	// A rename DSM may still apply leaves the next read to take the name DSM
	// shows under the id.
	markers.RenamePending = spec.Name != saved && (markers.RenamePending || mayHaveApplied(writeErr))
	resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, markers)...)
}

// mayHaveApplied reports whether DSM may have acted on a write that answered
// err.
func mayHaveApplied(err error) bool {
	return err == nil || client.OutcomeUnknown(err)
}

func (r *taskScheduledScriptResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state taskScheduledScriptResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	c := r.data.Client
	id := state.ID.ValueInt64()

	current, found, err := dsmtask.FindScheduled(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM scheduled task before delete", err)
		return
	}

	if !found {
		return
	}

	if detail := replacedDetail(state, current, false); detail != "" {
		resp.Diagnostics.AddError("Scheduled task was replaced outside Terraform", detail+renameHint(markers))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM scheduled task",
		Err:     dsmtask.DeleteScheduled(ctx, c, id, dsmtask.RealOwnerOf(current)),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmtask.FindScheduled(ctx, c, id)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmtask.CodeScheduledDeleteFailed },
		NotStored:   fmt.Sprintf("The scheduled task with id %d is still listed.", id),
	})
}

func (r *taskScheduledScriptResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		var identity taskScheduledScriptIdentityModel
		if resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...); resp.Diagnostics.HasError() {
			return
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identity.ID)...)

		return
	}

	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 0 {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("The import ID of a scheduled task is DSM's id of the task, a number such as 3, not %q. The ids are listed by the synology_tasks data source.", req.ID))

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// replacedDetail explains why DSM's task with the id in state is not the one
// Terraform manages, or returns "". DSM gives a new task the id of a deleted
// one, so a task of another type or name under the id is taken for another
// task: one renamed in DSM is refused too, rather than risk changing a
// stranger's task. A name that is unknown, as after an import, binds to
// whatever DSM holds, and so does any name when bind is set: only Read sets
// it, after a rename by Terraform DSM never confirmed. Update and Delete
// never bind, so a plan made without a refresh cannot write to or delete
// another task under the id.
func replacedDetail(state taskScheduledScriptResourceModel, l dsmtask.Listed, bind bool) string {
	id := state.ID.ValueInt64()
	exits := "Rename it back in DSM if it is the task Terraform manages; otherwise forget the old one with a removed block " +
		"(lifecycle { destroy = false }) and import or create the task again."

	switch {
	case l.Type != dsmtask.TypeScript:
		return fmt.Sprintf("DSM's task with id %d is a task of type %q, not a user-defined script, so it is not the task Terraform "+
			"manages, and the provider will not change or delete it. Forget it with a removed block (lifecycle { destroy = false }) "+
			"to create the task again.", id, l.Type)
	case !bind && !state.Name.IsNull() && !state.Name.IsUnknown() && l.Name != state.Name.ValueString():
		return fmt.Sprintf("DSM's task with id %d is named %q, but state has %q. DSM gives a new task the id of a deleted one, so the "+
			"provider cannot tell a task renamed in DSM from another task, and will not change or delete it. %s", id, l.Name, state.Name.ValueString(), exits)
	}

	return ""
}

// renameHint points to a refresh when a rename by Terraform was never
// confirmed: only a refresh takes the name DSM shows under the id.
func renameHint(m kit.Markers) string {
	if !m.RenamePending {
		return ""
	}

	return " An earlier rename of this task by Terraform was never confirmed. If DSM's task under the id is that task, refresh " +
		"(plan without -refresh=false), which takes the name DSM shows."
}

// setState writes an observed task to state and identity, and reports
// whether it did. show keeps DSM's script in state; without it the script
// stays null, as it does while managed write-only. Only its own errors stop
// it: the caller's diagnostics may already hold the error of a write DSM
// applied, and state must follow DSM all the same.
func (r *taskScheduledScriptResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, o observed,
	show bool, version types.Int64, diags *diag.Diagnostics,
) bool {
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	t := o.task

	if t.Schedule == nil {
		kit.AddError(&own, "Reading DSM scheduled task", t.ScheduleErr)
		return false
	}

	schedule, d := scheduleValue(*t.Schedule)
	own.Append(d...)

	notify, d := notificationValue(t.Notify != nil && *t.Notify, deref(t.NotifyMail), t.NotifyOnError != nil && *t.NotifyOnError)
	own.Append(d...)

	script := types.StringNull()
	if show {
		script = types.StringValue(deref(t.Script))
	}

	if own.HasError() {
		return false
	}

	own.Append(state.Set(ctx, taskScheduledScriptResourceModel{
		ID:              types.Int64Value(t.ID),
		Name:            types.StringValue(t.Name),
		Owner:           types.StringValue(t.Owner),
		Enabled:         types.BoolValue(t.Enabled),
		Script:          script,
		ScriptWO:        types.StringNull(),
		ScriptWOVersion: version,
		Schedule:        schedule,
		Notification:    notify,
	})...)

	if identity != nil {
		own.Append(identity.Set(ctx, taskScheduledScriptIdentityModel{ID: types.Int64Value(t.ID)})...)
	}

	return !own.HasError()
}

// showsScript reports whether a read keeps DSM's script in state: state holds
// the script already, or the task was just imported (state has no name yet).
// A script managed write-only, or being switched to it, stays null.
func showsScript(state taskScheduledScriptResourceModel) bool {
	return !state.Script.IsNull() || state.Name.IsNull()
}

func deref(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

// checkTaskName checks a triggered task's name: not empty, at most 128
// characters, as DSM's UI allows, and without brackets, which DSM uses to
// list dependencies.
func checkTaskName(name types.String) diag.Diagnostics {
	var diags diag.Diagnostics

	if name.IsNull() || name.IsUnknown() {
		return diags
	}

	n := name.ValueString()

	switch {
	case strings.TrimSpace(n) == "":
		diags.AddAttributeError(path.Root("name"), "Invalid task name", "A task name must not be empty.")
	case len([]rune(n)) > 128:
		diags.AddAttributeError(path.Root("name"), "Invalid task name", "A task name is at most 128 characters long.")
	case strings.ContainsAny(n, "[]"):
		diags.AddAttributeError(path.Root("name"), "Invalid task name", "A task name must not contain [ or ], which DSM uses to list dependencies.")
	}

	return diags
}

// checkOwner checks an owner name is not empty, has no surrounding spaces and
// spells root in lower case: DSM may match account names whatever their case
// and spaces, so another spelling would run as root without the root opt-in
// seeing it, and would never read back as configured.
func checkOwner(owner types.String) diag.Diagnostics {
	var diags diag.Diagnostics

	if owner.IsNull() || owner.IsUnknown() {
		return diags
	}

	switch o := owner.ValueString(); {
	case strings.TrimSpace(o) == "":
		diags.AddAttributeError(path.Root("owner"), "Invalid owner", "Set owner to a local user name or root.")
	case strings.TrimSpace(o) != o:
		diags.AddAttributeError(path.Root("owner"), "Invalid owner", "Write the owner without surrounding spaces.")
	case dsmtask.IsRoot(o) && o != dsmtask.RootOwner:
		diags.AddAttributeError(path.Root("owner"), "Invalid owner", "Write root in lower case: "+strconv.Quote(dsmtask.RootOwner)+".")
	}

	return diags
}

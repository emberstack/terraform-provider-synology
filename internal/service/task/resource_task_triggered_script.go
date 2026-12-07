package task

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const triggeredKind = "triggered task"

var (
	_ resource.ResourceWithConfigure      = (*taskTriggeredScriptResource)(nil)
	_ resource.ResourceWithImportState    = (*taskTriggeredScriptResource)(nil)
	_ resource.ResourceWithIdentity       = (*taskTriggeredScriptResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*taskTriggeredScriptResource)(nil)
	_ resource.ResourceWithValidateConfig = (*taskTriggeredScriptResource)(nil)
)

// NewTaskTriggeredScriptResource returns the synology_task_triggered_script
// resource.
func NewTaskTriggeredScriptResource() resource.Resource {
	return &taskTriggeredScriptResource{}
}

type taskTriggeredScriptResource struct {
	data *kit.ProviderData
}

type taskTriggeredScriptResourceModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Owner           types.String `tfsdk:"owner"`
	Event           types.String `tfsdk:"event"`
	Enabled         types.Bool   `tfsdk:"enabled"`
	DependsOnTasks  types.List   `tfsdk:"depends_on_tasks"`
	Script          types.String `tfsdk:"script"`
	ScriptWO        types.String `tfsdk:"script_wo"`
	ScriptWOVersion types.Int64  `tfsdk:"script_wo_version"`
	Notification    types.Object `tfsdk:"notification"`
}

type taskTriggeredScriptIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *taskTriggeredScriptResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_task_triggered_script"
}

func (r *taskTriggeredScriptResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description:   "The task name.",
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"name": schema.StringAttribute{
			Description: "Task name, which DSM keys triggered tasks by: at most 128 characters, without `[` or `]`. Changing it " +
				"replaces the task. Creating refuses a name a triggered task already has (import that task instead).",
			Required:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"owner": schema.StringAttribute{
			Description: ownerDescription,
			Required:    true,
		},
		"event": schema.StringAttribute{
			Description: "When the script runs: `bootup`, after DSM starts, or `shutdown`, while it stops. Changing it replaces the " +
				"task, as DSM's UI does not change it either.",
			Required:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"enabled": schema.BoolAttribute{
			Description: "Whether the event runs the task. Defaults to `true`.",
			Optional:    true,
			Computed:    true,
			Default:     booldefault.StaticBool(true),
		},
		"depends_on_tasks": schema.ListAttribute{
			Description: "Names of triggered tasks of the same event that run before this one, in order. When such a task is " +
				"deleted, DSM drops it from this list.",
			Optional:    true,
			ElementType: types.StringType,
		},
		"notification": notificationAttribute(),
	}
	scriptAttributes(attrs)
	attrs["script"] = withNote(attrs["script"], " DSM cannot store a triggered task's script that contains `%`; run such commands from a script file.")

	resp.Schema = schema.Schema{
		Description: "A task that runs a user-defined script when DSM boots or shuts down (Control Panel > Task Scheduler > Create > " +
			"Triggered Task > User-defined script). Creating and changing it needs `allow_script_tasks` in the provider " +
			"configuration, and a task owned by `root` also `allow_root_tasks`. DSM keys such tasks by name and keeps no other id, " +
			"so a task deleted and created again under the same name in DSM is taken for the same task. A task owned by uid 0 runs as " +
			"root whatever name DSM shows with it. A triggered task that does not run a user-defined script is never imported, " +
			"changed or deleted; forget one with a `removed` block (`lifecycle { destroy = false }`). Destroying deletes the task.",
		Attributes: attrs,
	}
}

func (r *taskTriggeredScriptResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				Description:       "Task name.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *taskTriggeredScriptResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *taskTriggeredScriptResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(checkScript(config.Script, config.ScriptWO, config.ScriptWOVersion)...)
	resp.Diagnostics.Append(checkNotification(ctx, config.Notification)...)
	resp.Diagnostics.Append(checkTaskName(config.Name)...)

	for name, v := range map[string]types.String{"script": config.Script, "script_wo": config.ScriptWO} {
		if !v.IsNull() && !v.IsUnknown() && strings.Contains(v.ValueString(), "%") {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Script not storable", "T"+dsmtask.ScriptPercentProblem[1:]+".")
		}
	}
	resp.Diagnostics.Append(checkOwner(config.Owner)...)

	if !config.Event.IsNull() && !config.Event.IsUnknown() && !slices.Contains(dsmtask.Events, config.Event.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("event"), "Invalid event", "event must be one of "+strings.Join(dsmtask.Events, ", ")+".")
	}

	if config.DependsOnTasks.IsUnknown() {
		return
	}

	for _, e := range config.DependsOnTasks.Elements() {
		s, ok := e.(types.String)
		if !ok || s.IsUnknown() {
			continue
		}

		switch {
		case s.IsNull() || strings.TrimSpace(s.ValueString()) == "" || strings.ContainsAny(s.ValueString(), "[]"):
			resp.Diagnostics.AddAttributeError(path.Root("depends_on_tasks"), "Invalid task name",
				"Each entry names a triggered task: not empty, and without [ or ].")
		case !config.Name.IsUnknown() && s.ValueString() == config.Name.ValueString():
			resp.Diagnostics.AddAttributeError(path.Root("depends_on_tasks"), "Task depends on itself", "A task cannot run after itself.")
		}
	}
}

func (r *taskTriggeredScriptResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	var plan, state taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}

	if resp.Diagnostics.HasError() {
		return
	}

	root := dsmtask.IsRoot(plan.Owner.ValueString()) || dsmtask.IsRoot(state.Owner.ValueString())

	// DSM runs a task owned by uid 0 as root whatever name goes with it, and
	// state keeps only the name. A read that fails is left to the apply,
	// which checks again.
	if !root && r.data != nil && r.data.AllowScriptTasks && !r.data.AllowRootTasks && !req.State.Raw.IsNull() {
		if t, found, err := dsmtask.FindTriggered(ctx, r.data.Client, state.Name.ValueString()); err == nil && found {
			root = t.Root()
		}
	}

	resp.Diagnostics.Append(gate(r.data, "This triggered task", root)...)

	if dsmtask.IsRoot(plan.Owner.ValueString()) {
		rootWarning(&resp.Diagnostics, plan.Name.ValueString())
	}
}

// spec builds what a write sends from the plan, with the owner's uid.
func (r *taskTriggeredScriptResource) spec(ctx context.Context, plan taskTriggeredScriptResourceModel, script string) (dsmtask.TriggeredSpec, diag.Diagnostics) {
	var diags diag.Diagnostics

	var depends []string
	if !plan.DependsOnTasks.IsNull() {
		diags.Append(plan.DependsOnTasks.ElementsAs(ctx, &depends, false)...)
	}

	n, d := readNotification(ctx, plan.Notification)
	diags.Append(d...)

	spec := dsmtask.TriggeredSpec{
		Name:          plan.Name.ValueString(),
		Owner:         plan.Owner.ValueString(),
		Event:         plan.Event.ValueString(),
		DependsOn:     depends,
		Enabled:       plan.Enabled.ValueBool(),
		Script:        script,
		Notify:        n.On,
		NotifyMail:    n.Emails,
		NotifyOnError: n.OnlyOnError,
	}

	if diags.HasError() || dsmtask.IsRoot(spec.Owner) {
		return spec, diags
	}

	// DSM stores whatever uid and name it is sent, so the provider looks the
	// owner up itself.
	u, found, err := dsmuser.Find(ctx, r.data.Client, spec.Owner)

	switch {
	case err != nil:
		kit.AddError(&diags, "Reading DSM users", err)
	case !found:
		diags.AddAttributeError(path.Root("owner"), "No such user",
			fmt.Sprintf("DSM has no local user named %q. Set owner to a local user name or root.", spec.Owner))
	default:
		spec.OwnerUID = *u.UID
	}

	return spec, diags
}

// triggeredShows reports whether DSM's task is what spec wrote, owner uid
// included: DSM stores whatever uid it is sent, and runs the task as root
// for uid 0.
func triggeredShows(got dsmtask.Triggered, spec dsmtask.TriggeredSpec) bool {
	if got.Name != spec.Name || got.Owner != spec.Owner || got.OwnerUID != spec.UID() || got.Event != spec.Event || got.Enabled != spec.Enabled ||
		got.OperationType != dsmtask.OperationScript || got.Script != spec.Script || !slices.Equal(got.DependsOn, spec.DependsOn) {
		return false
	}

	notify := got.Notify != nil && *got.Notify
	if notify != spec.Notify {
		return false
	}

	return !notify || (got.NotifyMail != nil && *got.NotifyMail == strings.Join(spec.NotifyMail, ",") &&
		got.NotifyOnError != nil && *got.NotifyOnError == spec.NotifyOnError)
}

func (r *taskTriggeredScriptResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := plan.Name.ValueString()

	if resp.Diagnostics.Append(gate(r.data, "This triggered task", dsmtask.IsRoot(plan.Owner.ValueString()))...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	_, exists, err := dsmtask.FindTriggered(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM triggered tasks before create", err)
		return
	}

	if exists {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Triggered task already exists",
			fmt.Sprintf("DSM already has a triggered task named %q. The provider never adopts an existing task; import it with an import block instead.", name))

		return
	}

	script, diags := scriptToSend(ctx, req.Config, plan.Script, plan.ScriptWOVersion, types.Int64Null(), "", true)
	resp.Diagnostics.Append(diags...)

	spec, diags := r.spec(ctx, plan, script)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	if err := dsmtask.CreateTriggered(ctx, c, spec); err != nil {
		if client.OutcomeUnknown(err) {
			// Read instead of sending the create again. DSM answers a name
			// another task took meanwhile with the same code as a busy
			// system, so only a task that is exactly what was sent is saved.
			if t, found, readErr := dsmtask.FindTriggered(ctx, c, name); readErr == nil && found && triggeredShows(t, spec) {
				r.setState(ctx, &resp.State, resp.Identity, t, !plan.Script.IsNull(), plan.DependsOnTasks, plan.ScriptWOVersion, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, triggeredKind, name, false)
			}
		}

		kit.AddError(&resp.Diagnostics, "Creating DSM triggered task", err)

		return
	}

	var created *dsmtask.Triggered

	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		t, found, err := dsmtask.FindTriggered(ctx, c, name)
		if found {
			created = &t
		}

		return found && triggeredShows(t, spec), err
	})

	switch {
	case err != nil && created == nil:
		kit.CreatedUnread(&resp.Diagnostics, triggeredKind, name, err)
		return
	case err != nil:
		// A read showed the task before reading failed: it is saved as
		// tainted, with the error.
		kit.AddError(&resp.Diagnostics, "Reading DSM triggered task after create", err)
	case created == nil:
		resp.Diagnostics.AddError("DSM accepted the create, but the task did not appear",
			fmt.Sprintf("No triggered task named exactly %q appeared. Check Control Panel > Task Scheduler.", name))

		return
	}

	r.setState(ctx, &resp.State, resp.Identity, *created, !plan.Script.IsNull(), plan.DependsOnTasks, plan.ScriptWOVersion, &resp.Diagnostics)

	if !converged && err == nil {
		kit.NotStored(&resp.Diagnostics, triggeredKind, "owner, event, dependencies, script or notification", false)
	}
}

func (r *taskTriggeredScriptResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	t, found, err := dsmtask.FindTriggered(ctx, r.data.Client, state.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM triggered task", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, taskTriggeredScriptIdentityModel{Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if t.OperationType != dsmtask.OperationScript {
		resp.Diagnostics.AddError("Triggered task is not a user-defined script", notScriptDetail(t))
		return
	}

	r.setState(ctx, &resp.State, resp.Identity, t, showsTriggeredScript(state), state.DependsOnTasks, state.ScriptWOVersion, &resp.Diagnostics)
}

func (r *taskTriggeredScriptResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	root := dsmtask.IsRoot(plan.Owner.ValueString()) || dsmtask.IsRoot(state.Owner.ValueString())
	if resp.Diagnostics.Append(gate(r.data, "This triggered task", root)...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	current, found, err := dsmtask.FindTriggered(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM triggered task before update", err)
		return
	}

	switch {
	case !found:
		// DSM answers a set of a missing task with success and creates
		// nothing.
		resp.Diagnostics.AddError("Triggered task was deleted outside Terraform",
			fmt.Sprintf("DSM has no triggered task named %q any more. Refresh, and Terraform plans to create it again.", name))

		return
	case current.OperationType != dsmtask.OperationScript:
		resp.Diagnostics.AddError("Triggered task is not a user-defined script", notScriptDetail(current))
		return
	}

	// DSM runs a task owned by uid 0 as root whatever name goes with it; the
	// gate above saw only the names in state and plan.
	if resp.Diagnostics.Append(gate(r.data, "This triggered task", current.Root())...); resp.Diagnostics.HasError() {
		return
	}

	script, diags := scriptToSend(ctx, req.Config, plan.Script, plan.ScriptWOVersion, state.ScriptWOVersion, current.Script, false)
	resp.Diagnostics.Append(diags...)

	spec, diags := r.spec(ctx, plan, script)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	var updated *dsmtask.Triggered

	writeErr := dsmtask.SetTriggered(ctx, c, spec)

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM triggered task",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			t, found, err := dsmtask.FindTriggered(ctx, c, name)
			if found {
				updated = &t
			}

			return found && triggeredShows(t, spec), err
		},
		NotStored: "The task reads back differently from the configuration.",
	})

	// A write-only script DSM did not show may still be applied later, so
	// until DSM shows it state keeps no script: a read never copies a
	// write-only script into state.
	pendingWriteOnly := plan.Script.IsNull() && mayHaveApplied(writeErr)

	switch {
	case updated != nil:
		// State takes the plan's script mode and version once DSM shows the
		// script sent; until then it keeps the prior version.
		show, version := showsTriggeredScript(state) && !pendingWriteOnly, state.ScriptWOVersion
		if updated.Script == script {
			show, version = !plan.Script.IsNull(), plan.ScriptWOVersion
		}

		r.setState(ctx, &resp.State, resp.Identity, *updated, show, plan.DependsOnTasks, version, &resp.Diagnostics)
	case pendingWriteOnly && !state.Script.IsNull():
		state.Script = types.StringNull()
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
}

func (r *taskTriggeredScriptResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	tasks, err := dsmtask.ListTriggered(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM triggered tasks before delete", err)
		return
	}

	var (
		dependents []string
		current    *dsmtask.Triggered
	)

	for _, t := range tasks {
		if t.Name == name {
			current = &t
		}

		if slices.Contains(t.DependsOn, name) {
			dependents = append(dependents, t.Name)
		}
	}

	switch {
	case current == nil:
		return
	case current.OperationType != dsmtask.OperationScript:
		resp.Diagnostics.AddError("Triggered task is not a user-defined script", notScriptDetail(*current))
		return
	}

	if len(dependents) > 0 {
		resp.Diagnostics.AddWarning("Other tasks depended on the deleted task",
			fmt.Sprintf("DSM removes %q from the dependencies of %s, which no longer wait for it.", name, strings.Join(quoted(dependents), ", ")))
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM triggered task",
		Err:     dsmtask.DeleteTriggered(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmtask.FindTriggered(ctx, c, name)
			return !found, err
		},
		NotStored: fmt.Sprintf("The triggered task %q is still listed.", name),
	})
}

func (r *taskTriggeredScriptResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}

func quoted(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, fmt.Sprintf("%q", n))
	}

	return out
}

// setState writes an observed task to state and identity. show keeps DSM's
// script in state; without it the script stays null, as it does while
// managed write-only. dependsOn is the list the configuration or state holds,
// which decides whether no dependencies read as null or as an empty list.
// Only its own errors stop it: the caller's diagnostics may already hold the
// error of a write DSM applied, and state must follow DSM all the same.
func (r *taskTriggeredScriptResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, t dsmtask.Triggered,
	show bool, dependsOn types.List, version types.Int64, diags *diag.Diagnostics,
) {
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	notify, d := notificationValue(t.Notify != nil && *t.Notify, deref(t.NotifyMail), t.NotifyOnError != nil && *t.NotifyOnError)
	own.Append(d...)

	depends := types.ListNull(types.StringType)
	if !dependsOn.IsNull() && !dependsOn.IsUnknown() && len(dependsOn.Elements()) == 0 {
		depends = types.ListValueMust(types.StringType, nil)
	}

	if len(t.DependsOn) > 0 {
		list, d := types.ListValueFrom(ctx, types.StringType, t.DependsOn)
		own.Append(d...)

		depends = list
	}

	script := types.StringNull()
	if show {
		script = types.StringValue(t.Script)
	}

	if own.HasError() {
		return
	}

	own.Append(state.Set(ctx, taskTriggeredScriptResourceModel{
		ID:              types.StringValue(t.Name),
		Name:            types.StringValue(t.Name),
		Owner:           types.StringValue(t.Owner),
		Event:           types.StringValue(t.Event),
		Enabled:         types.BoolValue(t.Enabled),
		DependsOnTasks:  depends,
		Script:          script,
		ScriptWO:        types.StringNull(),
		ScriptWOVersion: version,
		Notification:    notify,
	})...)

	if identity != nil {
		own.Append(identity.Set(ctx, taskTriggeredScriptIdentityModel{Name: types.StringValue(t.Name)})...)
	}
}

// showsTriggeredScript reports whether a read keeps DSM's script in state:
// state holds the script already, or the task was just imported (state has
// no id yet). A script managed write-only, or being switched to it, stays
// null.
func showsTriggeredScript(state taskTriggeredScriptResourceModel) bool {
	return !state.Script.IsNull() || state.ID.IsNull()
}

// notScriptDetail explains why a triggered task of another operation type is
// not managed.
func notScriptDetail(t dsmtask.Triggered) string {
	return fmt.Sprintf("DSM's triggered task %q has operation type %q, not a user-defined script, so it is not a task this resource "+
		"manages, and the provider will not change or delete it. Forget it with a removed block (lifecycle { destroy = false }).",
		t.Name, t.OperationType)
}

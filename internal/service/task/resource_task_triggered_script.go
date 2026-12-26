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
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const triggeredKind = "triggered task"

var (
	_ resource.ResourceWithConfigure      = (*taskTriggeredScriptResource)(nil)
	_ resource.ResourceWithImportState    = (*taskTriggeredScriptResource)(nil)
	_ resource.ResourceWithIdentity       = (*taskTriggeredScriptResource)(nil)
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
			Description: "Task name, which DSM keys triggered tasks by, without `][`, which separates the names in `depends_on_tasks`. Changing it " +
				"replaces the task. Creating refuses a name a triggered task already has (import that task instead).",
			Required:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"owner": schema.StringAttribute{
			Description: ownerDescription,
			Required:    true,
		},
		"event": schema.StringAttribute{
			Description: "The event that runs the script. DSM 7.4.1 offers `bootup`, after DSM starts, and `shutdown`, while it " +
				"stops; it stores any other name unchecked. Changed in place, which DSM's UI does not offer.",
			Required: true,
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
	scriptAttributes(attrs, "DSM cannot store a triggered task's script that contains `%`; run such commands from a script file.")

	resp.Schema = schema.Schema{
		Description: "A task that runs a user-defined script when DSM boots or shuts down (Control Panel > Task Scheduler > Create > " +
			"Triggered Task > User-defined script). DSM keys such tasks by name and keeps no other id, so a task deleted and " +
			"created again under the same name in DSM is taken for the same task. A task DSM holds under uid 0 is " +
			"shown as owned by `root`, whatever name DSM keeps with it. A triggered task that does not run a user-defined script is never imported, " +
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
	resp.Diagnostics.Append(checkTriggeredName(config.Name)...)

	for name, v := range map[string]types.String{"script": config.Script, "script_wo": config.ScriptWO} {
		if kit.Known(v) && strings.Contains(v.ValueString(), "%") {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Script not storable",
				"The script contains %, which DSM's EventScheduler cannot store: it answers HTTP 502 and stores nothing. Move the command "+
					"into a script file and run that file instead.")
		}
	}

	resp.Diagnostics.Append(checkOwner(config.Owner)...)

	if config.DependsOnTasks.IsUnknown() {
		return
	}

	for _, e := range config.DependsOnTasks.Elements() {
		s, ok := e.(types.String)
		if !ok || s.IsUnknown() {
			continue
		}

		if s.IsNull() || strings.TrimSpace(s.ValueString()) == "" || strings.Contains(s.ValueString(), "][") {
			resp.Diagnostics.AddAttributeError(path.Root("depends_on_tasks"), "Invalid task name",
				"Each entry names a triggered task: not empty, and without ][.")
		}
	}
}

// checkTriggeredName checks a triggered task's name: not empty, and without
// "][". DSM stores a name with brackets, and lists dependencies as "[a][b]", so
// only that pair would read back as two names.
func checkTriggeredName(name types.String) diag.Diagnostics {
	var diags diag.Diagnostics

	if !kit.Known(name) {
		return diags
	}

	n := name.ValueString()

	switch {
	case strings.TrimSpace(n) == "":
		diags.AddAttributeError(path.Root("name"), "Invalid task name", "A task name must not be empty.")
	case strings.Contains(n, "]["):
		diags.AddAttributeError(path.Root("name"), "Invalid task name", "A task name must not contain ][, which DSM puts between the names of a list of dependencies.")
	}

	return diags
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

// triggeredMatches reports whether DSM's task is what spec wrote, owner uid
// included: DSM stores whatever uid it is sent.
func triggeredMatches(got dsmtask.Triggered, spec dsmtask.TriggeredSpec) bool {
	return got.Name == spec.Name && got.Owner == spec.Owner && got.OwnerUID == spec.UID() && got.Event == spec.Event &&
		got.Enabled == spec.Enabled && got.OperationType == dsmtask.OperationScript && got.Script == spec.Script &&
		slices.Equal(got.DependsOn, spec.DependsOn) &&
		notificationMatches(got.Notify, got.NotifyMail, got.NotifyOnError,
			notification{On: spec.Notify, Emails: spec.NotifyMail, OnlyOnError: spec.NotifyOnError})
}

func (r *taskTriggeredScriptResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := plan.Name.ValueString()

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

	planned := scriptMode{Keep: !plan.Script.IsNull(), Version: plan.ScriptWOVersion}

	if err := dsmtask.CreateTriggered(ctx, c, spec); err != nil {
		if client.OutcomeUnknown(err) {
			// Read instead of sending the create again. DSM answers a name
			// another task took meanwhile with the same code as a busy
			// system, so only a task that is exactly what was sent is saved.
			if t, found, readErr := dsmtask.FindTriggered(ctx, c, name); readErr == nil && found && triggeredMatches(t, spec) {
				r.setState(ctx, &resp.State, resp.Identity, t, planned, plan.DependsOnTasks, &resp.Diagnostics)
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

		return found && triggeredMatches(t, spec), err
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

	r.setState(ctx, &resp.State, resp.Identity, *created, planned, plan.DependsOnTasks, &resp.Diagnostics)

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

	mode := scriptMode{Keep: keepsTriggeredScript(state), Version: state.ScriptWOVersion}
	r.setState(ctx, &resp.State, resp.Identity, t, mode, state.DependsOnTasks, &resp.Diagnostics)
}

func (r *taskTriggeredScriptResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state taskTriggeredScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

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

			return found && triggeredMatches(t, spec), err
		},
		NotStored: "The task reads back differently from the configuration.",
	})

	var shown *string
	if updated != nil {
		shown = &updated.Script
	}

	mode := scriptModeAfter(scriptMode{Keep: !plan.Script.IsNull(), Version: plan.ScriptWOVersion},
		scriptMode{Keep: keepsTriggeredScript(state), Version: state.ScriptWOVersion}, script, shown, writeErr)

	switch {
	case updated != nil:
		r.setState(ctx, &resp.State, resp.Identity, *updated, mode, plan.DependsOnTasks, &resp.Diagnostics)
	case !mode.Keep && !state.Script.IsNull():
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
			continue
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

	deleted := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM triggered task",
		Err:     dsmtask.DeleteTriggered(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmtask.FindTriggered(ctx, c, name)
			return !found, err
		},
		NotStored: fmt.Sprintf("The triggered task %q is still listed.", name),
	})

	if deleted && len(dependents) > 0 {
		resp.Diagnostics.AddWarning("Other tasks depended on the deleted task",
			fmt.Sprintf("DSM removed %q from the dependencies of %s, which no longer wait for it.", name, strings.Join(quoted(dependents), ", ")))
	}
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

// setState writes an observed task to state and identity. dependsOn is the
// list the configuration or state holds, which decides whether no dependencies
// read as null or as an empty list. Only its own errors stop it: the caller's
// diagnostics may already hold the error of a write DSM applied, and state must
// follow DSM all the same.
func (r *taskTriggeredScriptResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, t dsmtask.Triggered,
	mode scriptMode, dependsOn types.List, diags *diag.Diagnostics,
) {
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	notify, d := notificationValue(t.Notify != nil && *t.Notify, dsm.Deref(t.NotifyMail), t.NotifyOnError != nil && *t.NotifyOnError)
	own.Append(d...)

	depends := types.ListNull(types.StringType)
	if kit.Known(dependsOn) && len(dependsOn.Elements()) == 0 {
		depends = types.ListValueMust(types.StringType, nil)
	}

	if len(t.DependsOn) > 0 {
		list, d := types.ListValueFrom(ctx, types.StringType, t.DependsOn)
		own.Append(d...)

		depends = list
	}

	// DSM keeps uid and name apart, and root is uid 0: a task under it whose
	// name says otherwise shows as root's, so that the next set corrects it.
	owner := t.Owner
	if t.OwnerUID == dsmtask.RootUID {
		owner = dsmtask.RootOwner
	}

	script := types.StringNull()
	if mode.Keep {
		script = types.StringValue(t.Script)
	}

	if own.HasError() {
		return
	}

	own.Append(state.Set(ctx, taskTriggeredScriptResourceModel{
		ID:              types.StringValue(t.Name),
		Name:            types.StringValue(t.Name),
		Owner:           types.StringValue(owner),
		Event:           types.StringValue(t.Event),
		Enabled:         types.BoolValue(t.Enabled),
		DependsOnTasks:  depends,
		Script:          script,
		ScriptWO:        types.StringNull(),
		ScriptWOVersion: mode.Version,
		Notification:    notify,
	})...)

	if identity != nil {
		own.Append(identity.Set(ctx, taskTriggeredScriptIdentityModel{Name: types.StringValue(t.Name)})...)
	}
}

// keepsTriggeredScript reports whether a read keeps DSM's script in state:
// state holds the script already, or the task was just imported (state has
// no id yet). A script managed write-only, or being switched to it, stays
// null.
func keepsTriggeredScript(state taskTriggeredScriptResourceModel) bool {
	return !state.Script.IsNull() || state.ID.IsNull()
}

// notScriptDetail explains why a triggered task of another operation type is
// not managed.
func notScriptDetail(t dsmtask.Triggered) string {
	return fmt.Sprintf("DSM's triggered task %q has operation type %q, not a user-defined script, so it is not a task this resource "+
		"manages, and the provider will not change or delete it. Forget it with a removed block (lifecycle { destroy = false }).",
		t.Name, t.OperationType)
}

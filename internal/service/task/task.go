// Package task holds Task Scheduler's resources, data source and action:
// synology_task_scheduled_script, synology_task_triggered_script,
// synology_tasks and synology_task_run.
package task

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a task
// write.
const readBackBudget = 30 * time.Second

// gate refuses a change of a script task, or a run, that the provider's
// execution opt-ins do not allow. root is whether the task is, or becomes,
// owned by root. Without provider data, as before the provider is
// configured, it refuses nothing; the apply checks again.
func gate(data *kit.ProviderData, what string, root bool) diag.Diagnostics {
	var diags diag.Diagnostics

	switch {
	case data == nil:
	case !data.AllowScriptTasks:
		diags.AddError("Task scripts are not allowed by the provider configuration",
			fmt.Sprintf("%s runs a script on DSM with every right of its owner. Set allow_script_tasks = true in the provider block "+
				"(or SYNOLOGY_ALLOW_SCRIPT_TASKS=true) to allow it. Destroying a task needs no opt-in.", what))
	case root && !data.AllowRootTasks:
		diags.AddError("Root tasks are not allowed by the provider configuration",
			fmt.Sprintf("%s involves a task owned by root, whose script runs with full control of DSM. Set allow_root_tasks = true in "+
				"the provider block (or SYNOLOGY_ALLOW_ROOT_TASKS=true) to allow it. Destroying a task needs no opt-in.", what))
	}

	return diags
}

// rootWarning is shown on every plan that creates or changes a root-owned
// task.
func rootWarning(diags *diag.Diagnostics, name string) {
	diags.AddWarning("The task's script runs as root",
		fmt.Sprintf("The task %q is owned by root: its script runs with full control of DSM, and whoever can change the script, "+
			"in Terraform or in DSM, controls the NAS. Each write confirms the provider's password with DSM again.", name))
}

// notificationModel is the optional mail notification of a task.
type notificationModel struct {
	Emails      types.List `tfsdk:"emails"`
	OnlyOnError types.Bool `tfsdk:"only_on_error"`
}

var notificationAttrTypes = map[string]attr.Type{
	"emails":        types.ListType{ElemType: types.StringType},
	"only_on_error": types.BoolType,
}

func notificationAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Description: "Mail DSM sends after the task runs, through the mail server set in Control Panel > Notification > Email. " +
			"Without the block DSM sends none.",
		Optional: true,
		Attributes: map[string]schema.Attribute{
			"emails": schema.ListAttribute{
				Description: "Addresses to notify; at least one, each without a comma or surrounding spaces.",
				Required:    true,
				ElementType: types.StringType,
			},
			"only_on_error": schema.BoolAttribute{
				Description: "Send mail only when the script ends with an error. Defaults to `false`.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
		},
	}
}

// notification is a task's mail notification as the provider writes it.
type notification struct {
	On          bool
	Emails      []string
	OnlyOnError bool
}

// readNotification reads a notification block; null is off.
func readNotification(ctx context.Context, v types.Object) (notification, diag.Diagnostics) {
	if v.IsNull() || v.IsUnknown() {
		return notification{}, nil
	}

	var n notificationModel

	diags := v.As(ctx, &n, basetypes.ObjectAsOptions{})
	if diags.HasError() {
		return notification{}, diags
	}

	var emails []string
	diags.Append(n.Emails.ElementsAs(ctx, &emails, false)...)

	return notification{On: true, Emails: emails, OnlyOnError: n.OnlyOnError.ValueBool()}, diags
}

// checkNotification checks a configured notification block.
func checkNotification(ctx context.Context, v types.Object) diag.Diagnostics {
	var diags diag.Diagnostics

	if v.IsNull() || v.IsUnknown() {
		return diags
	}

	var n notificationModel
	if diags.Append(v.As(ctx, &n, basetypes.ObjectAsOptions{})...); diags.HasError() || n.Emails.IsUnknown() {
		return diags
	}

	if len(n.Emails.Elements()) == 0 {
		diags.AddAttributeError(path.Root("notification").AtName("emails"), "No addresses", "List at least one address to notify, or remove the notification block.")
	}

	for _, e := range n.Emails.Elements() {
		s, ok := e.(types.String)
		if ok && !s.IsUnknown() && (s.IsNull() || strings.TrimSpace(s.ValueString()) != s.ValueString() || s.ValueString() == "" ||
			strings.Contains(s.ValueString(), ",")) {
			diags.AddAttributeError(path.Root("notification").AtName("emails"), "Invalid address",
				"Each entry is one non-empty address without a comma or surrounding spaces: DSM keeps the list as one "+
					"comma-separated string, and the spaces do not read back.")
		}
	}

	return diags
}

// notificationValue is the state of a notification as DSM holds it: null
// while it is off.
func notificationValue(on bool, mail string, onlyOnError bool) (types.Object, diag.Diagnostics) {
	if !on {
		return types.ObjectNull(notificationAttrTypes), nil
	}

	var emails []attr.Value

	for _, e := range strings.Split(mail, ",") {
		if e = strings.TrimSpace(e); e != "" {
			emails = append(emails, types.StringValue(e))
		}
	}

	list, diags := types.ListValue(types.StringType, emails)
	if diags.HasError() {
		return types.ObjectNull(notificationAttrTypes), diags
	}

	obj, d := types.ObjectValue(notificationAttrTypes, map[string]attr.Value{"emails": list, "only_on_error": types.BoolValue(onlyOnError)})
	diags.Append(d...)

	return obj, diags
}

// scriptAttributes are the script attributes both script resources share.
func scriptAttributes(attrs map[string]schema.Attribute) {
	attrs["script"] = schema.StringAttribute{
		Description: "The script DSM runs with its shell, as the task's owner; at most 8192 bytes. Exactly one of `script` and " +
			"`script_wo` is required. It is kept in state and refreshed from DSM, so an edit made in DSM shows as a diff.",
		Optional: true,
	}
	attrs["script_wo"] = schema.StringAttribute{
		Description: "The script, write-only: never stored in state or plans, for a script that embeds a secret. It is sent on create " +
			"and whenever `script_wo_version` changes, so an edit made in DSM is not detected.",
		Optional:  true,
		WriteOnly: true,
		Sensitive: true,
	}
	attrs["script_wo_version"] = schema.Int64Attribute{
		Description: "Version of `script_wo`. Change it to send the script again. Required with `script_wo`.",
		Optional:    true,
	}
}

// withNote appends note to a string attribute's description.
func withNote(a schema.Attribute, note string) schema.Attribute {
	s, ok := a.(schema.StringAttribute)
	if !ok {
		return a
	}

	s.Description += note

	return s
}

// checkScript checks the script attributes of a configuration.
func checkScript(script, scriptWO types.String, version types.Int64) diag.Diagnostics {
	var diags diag.Diagnostics

	if script.IsUnknown() || scriptWO.IsUnknown() {
		return diags
	}

	switch {
	case script.IsNull() && scriptWO.IsNull():
		diags.AddAttributeError(path.Root("script"), "Missing script", "Set exactly one of script and script_wo.")
	case !script.IsNull() && !scriptWO.IsNull():
		diags.AddAttributeError(path.Root("script_wo"), "Conflicting script", "Set exactly one of script and script_wo.")
	case !scriptWO.IsNull() && version.IsNull():
		diags.AddAttributeError(path.Root("script_wo_version"), "Missing script_wo_version",
			"Set script_wo_version together with script_wo, and change it whenever the script should be sent again.")
	case scriptWO.IsNull() && !version.IsNull() && !version.IsUnknown():
		diags.AddAttributeError(path.Root("script_wo_version"), "script_wo_version without script_wo",
			"script_wo_version only means something together with script_wo.")
	}

	for name, v := range map[string]types.String{"script": script, "script_wo": scriptWO} {
		if !v.IsNull() && len(v.ValueString()) > dsmtask.MaxScript {
			diags.AddAttributeError(path.Root(name), "Script too long", fmt.Sprintf("A task's script is at most %d bytes long.", dsmtask.MaxScript))
		}
	}

	return diags
}

// writeOnlyScript returns the configured script_wo.
func writeOnlyScript(ctx context.Context, config tfsdk.Config) (string, diag.Diagnostics) {
	var wo types.String

	diags := config.GetAttribute(ctx, path.Root("script_wo"), &wo)

	return wo.ValueString(), diags
}

// scriptToSend returns the script a write sends: the configured script; or
// script_wo on create and when its version changed; or else the one DSM holds
// now, so a set that rewrites the whole task keeps it.
func scriptToSend(ctx context.Context, config tfsdk.Config, planScript types.String, planVersion, stateVersion types.Int64, current string, create bool) (string, diag.Diagnostics) {
	if !planScript.IsNull() {
		return planScript.ValueString(), nil
	}

	if create || !planVersion.Equal(stateVersion) {
		return writeOnlyScript(ctx, config)
	}

	return current, nil
}

const ownerDescription = "The account the script runs as: a local user name, or `root`, in lower case, which needs `allow_root_tasks` " +
	"and makes every write confirm the provider's password with DSM again. Changed in place."

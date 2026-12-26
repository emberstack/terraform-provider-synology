// Package task holds Task Scheduler's resources, data source and action:
// synology_task_scheduled_script, synology_task_triggered_script,
// synology_tasks and synology_task_run.
package task

import (
	"context"
	"fmt"
	"strconv"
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

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a task
// write.
const readBackBudget = 30 * time.Second

const ownerDescription = "The account the script runs as: a local user name, or `root`, in lower case, which makes " +
	"every write confirm the provider's password with DSM again. Changed in place."

// checkOwner checks an owner name is not empty, has no surrounding spaces and
// spells root in lower case. TaskScheduler refuses another spelling, and
// EventScheduler stores the account's own name, which would never read back as
// configured.
func checkOwner(owner types.String) diag.Diagnostics {
	var diags diag.Diagnostics

	if !kit.Known(owner) {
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

// mayHaveApplied reports whether DSM may have acted on a write that answered
// err.
func mayHaveApplied(err error) bool {
	return err == nil || client.OutcomeUnknown(err)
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
				Description: "Addresses to notify, each without a comma or surrounding spaces. DSM also stores an empty list.",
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
	if !kit.Known(v) {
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

	if !kit.Known(v) {
		return diags
	}

	var n notificationModel
	if diags.Append(v.As(ctx, &n, basetypes.ObjectAsOptions{})...); diags.HasError() || n.Emails.IsUnknown() {
		return diags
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

// notificationMatches reports whether the notification DSM shows, in the
// fields of its reply, is the one want wrote.
func notificationMatches(on *bool, mail *string, onlyOnError *bool, want notification) bool {
	if shown := on != nil && *on; shown != want.On {
		return false
	}

	return !want.On || (mail != nil && *mail == strings.Join(want.Emails, ",") && onlyOnError != nil && *onlyOnError == want.OnlyOnError)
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

// scriptAttributes adds the script attributes both script resources share to
// attrs. note ends the description of script.
func scriptAttributes(attrs map[string]schema.Attribute, note string) {
	attrs["script"] = schema.StringAttribute{
		Description: "The script DSM runs with its shell, as the task's owner. Exactly one of `script` and " +
			"`script_wo` is required. It is kept in state and refreshed from DSM, so an edit made in DSM shows as a diff. " + note,
		Optional: true,
	}
	attrs["script_wo"] = schema.StringAttribute{
		Description: "The script, write-only: the configured value is never stored in state or plans, for a script that embeds a " +
			"secret. It is sent on create and whenever `script_wo_version` changes, so an edit made in DSM is not detected. " +
			"Importing a task is the exception: it reads the script DSM holds into `script`, so that script is in the plan of the " +
			"import, and in state until the next apply. Change a secret the script embeds after importing it.",
		Optional:  true,
		WriteOnly: true,
		Sensitive: true,
	}
	attrs["script_wo_version"] = schema.Int64Attribute{
		Description: "Version of `script_wo`. Change it to send the script again. Required with `script_wo`.",
		Optional:    true,
	}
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
	default:
		kit.CheckSecretVersion("script_wo", scriptWO, version, &diags)
	}

	return diags
}

// checkScriptLength checks the script of a scheduled task is not longer than
// DSM keeps. DSM stores a triggered task's script whatever its length.
func checkScriptLength(script, scriptWO types.String) diag.Diagnostics {
	var diags diag.Diagnostics

	for name, v := range map[string]types.String{"script": script, "script_wo": scriptWO} {
		if kit.Known(v) && len(v.ValueString()) > dsmtask.MaxScript {
			diags.AddAttributeError(path.Root(name), "Script too long",
				fmt.Sprintf("A scheduled task's script is at most %d bytes long.", dsmtask.MaxScript))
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

// scriptMode is how state holds a task's script: Keep keeps the script DSM
// shows; without it the script stays null, as it does while it is managed
// write-only. Version is script_wo_version.
type scriptMode struct {
	Keep    bool
	Version types.Int64
}

// scriptModeAfter is the script mode state takes after a set. sent is the
// script the set sent, writeErr its error, and shown the script a read-back
// showed last, or nil when none saw the task.
//
// State takes the planned mode once DSM shows the script sent; until then it
// keeps the prior one, so the next apply sends the script again. A write-only
// script DSM did not show may still be applied later, so state then keeps no
// script: a read never copies a write-only script into state.
func scriptModeAfter(planned, prior scriptMode, sent string, shown *string, writeErr error) scriptMode {
	if shown != nil && *shown == sent {
		return planned
	}

	if !planned.Keep && mayHaveApplied(writeErr) {
		prior.Keep = false
	}

	return prior
}

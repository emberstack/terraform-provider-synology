package kit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// A settings resource manages a setting group DSM keeps once, such as the SMB
// service: it always exists, so the resource never creates or deletes it.
// Every setting is an Optional and Computed attribute with KeepUnset: a
// setting the configuration leaves unset is not managed, and state shows
// what DSM has. Create and Update run ApplySettings; Read refreshes every
// setting and never removes the resource; Delete changes nothing in DSM. The
// resource's id and its one identity attribute hold the group's name, the
// only valid import ID.

// SettingsIdentityAttribute is the identity attribute of every settings
// resource.
const SettingsIdentityAttribute = "service"

// SettingsDescription ends a settings resource's description, so every one
// explains the same behaviour the same way.
func SettingsDescription(group string) string {
	return "A setting left unset is not managed: Terraform shows what DSM has and never changes it. " +
		"Import with the ID `" + group + "`. Destroying the resource leaves DSM's settings as they are."
}

// SettingsIDAttribute is the schema of a settings resource's id, which holds
// group.
func SettingsIDAttribute(group string) schema.StringAttribute {
	return schema.StringAttribute{
		Description:   "Always `" + group + "`: DSM keeps one of this setting group.",
		Computed:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

// SettingsIdentitySchema is the identity schema of a settings resource.
func SettingsIdentitySchema(group string) identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			SettingsIdentityAttribute: identityschema.StringAttribute{
				Description:       "Always `" + group + "`.",
				RequiredForImport: true,
			},
		},
	}
}

// SetSettingsIdentity sets a settings resource's identity to group.
func SetSettingsIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, group string, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}

	diags.Append(identity.SetAttribute(ctx, path.Root(SettingsIdentityAttribute), types.StringValue(group))...)
}

// ImportSettings imports a settings resource: the import ID, or the identity,
// must be group. It sets id and the identity; Read fills in the settings.
// Nothing is written.
func ImportSettings(ctx context.Context, group string, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID

	if id == "" && req.Identity != nil {
		var v types.String

		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root(SettingsIdentityAttribute), &v)...)
		if resp.Diagnostics.HasError() {
			return
		}

		id = v.ValueString()
	}

	if id != group {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("DSM keeps one of this setting group, so the only import ID is %q; got %q.", group, id))

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(group))...)
	SetSettingsIdentity(ctx, resp.Identity, group, &resp.Diagnostics)
}

// KeepUnset returns a plan modifier for a setting: while the configuration
// leaves it unset, the plan keeps the value in state, so the setting is not
// managed and shows what DSM has. It works on every attribute type it is
// listed for. On create there is no state, and the value stays unknown
// until the apply reads DSM.
func KeepUnset() UnsetKept { return UnsetKept{} }

// UnsetKept is the plan modifier KeepUnset returns.
type UnsetKept struct{}

var (
	_ planmodifier.String = UnsetKept{}
	_ planmodifier.Bool   = UnsetKept{}
	_ planmodifier.Int64  = UnsetKept{}
	_ planmodifier.List   = UnsetKept{}
	_ planmodifier.Set    = UnsetKept{}
	_ planmodifier.Map    = UnsetKept{}
	_ planmodifier.Object = UnsetKept{}
)

func (UnsetKept) Description(context.Context) string {
	return "Unset in the configuration, the value is not managed and keeps what DSM has."
}

func (k UnsetKept) MarkdownDescription(ctx context.Context) string { return k.Description(ctx) }

// keep reports whether the plan takes the state's value: the resource exists,
// is not being destroyed, and the configuration leaves the value unset.
func keep(state, plan tftypes.Value, config attr.Value) bool {
	return !state.IsNull() && !plan.IsNull() && config.IsNull()
}

func (UnsetKept) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if keep(req.State.Raw, req.Plan.Raw, req.ConfigValue) {
		resp.PlanValue = req.StateValue
	}
}

func (UnsetKept) PlanModifyBool(_ context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if keep(req.State.Raw, req.Plan.Raw, req.ConfigValue) {
		resp.PlanValue = req.StateValue
	}
}

func (UnsetKept) PlanModifyInt64(_ context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	if keep(req.State.Raw, req.Plan.Raw, req.ConfigValue) {
		resp.PlanValue = req.StateValue
	}
}

func (UnsetKept) PlanModifyList(_ context.Context, req planmodifier.ListRequest, resp *planmodifier.ListResponse) {
	if keep(req.State.Raw, req.Plan.Raw, req.ConfigValue) {
		resp.PlanValue = req.StateValue
	}
}

func (UnsetKept) PlanModifySet(_ context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if keep(req.State.Raw, req.Plan.Raw, req.ConfigValue) {
		resp.PlanValue = req.StateValue
	}
}

func (UnsetKept) PlanModifyMap(_ context.Context, req planmodifier.MapRequest, resp *planmodifier.MapResponse) {
	if keep(req.State.Raw, req.Plan.Raw, req.ConfigValue) {
		resp.PlanValue = req.StateValue
	}
}

func (UnsetKept) PlanModifyObject(_ context.Context, req planmodifier.ObjectRequest, resp *planmodifier.ObjectResponse) {
	if keep(req.State.Raw, req.Plan.Raw, req.ConfigValue) {
		resp.PlanValue = req.StateValue
	}
}

// MergeSettings compares the configured settings with DSM's current ones, by
// key, as JSON values (so 1 and 1.0 are equal, and a key DSM lacks differs).
// It returns the settings that differ, with their configured values, and false
// when none does.
func MergeSettings(current, configured map[string]any) (map[string]any, bool) {
	changed := map[string]any{}

	for key, want := range configured {
		if have, ok := current[key]; !ok || !sameJSON(have, want) {
			changed[key] = want
		}
	}

	if len(changed) == 0 {
		return nil, false
	}

	return changed, true
}

// SettingsShow reports whether current shows every configured setting, as
// MergeSettings compares them.
func SettingsShow(current, configured map[string]any) bool {
	_, differs := MergeSettings(current, configured)

	return !differs
}

func sameJSON(a, b any) bool {
	na, okA := normalJSON(a)
	nb, okB := normalJSON(b)

	return okA && okB && bytes.Equal(na, nb)
}

// normalJSON encodes v, decodes it and encodes it again, so equal values
// encode alike whatever their Go types.
func normalJSON(v any) ([]byte, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, false
	}

	out, err := json.Marshal(decoded)

	return out, err == nil
}

// SettingsWrite is one create or update of a settings resource.
type SettingsWrite[T any] struct {
	// Kind names the setting group in messages, such as "SMB service".
	Kind string
	// Budget bounds the read-back.
	Budget time.Duration
	// Lock, when set, is held from the first read to the last, such as
	// dsm.Serialize for a group two resources write.
	Lock func() (unlock func())
	// Read reads the setting group from DSM.
	Read func(ctx context.Context) (T, error)
	// Check, when set, decides before Write whether DSM's current settings
	// allow the change. An error it adds refuses the apply.
	Check func(ctx context.Context, current T, diags *diag.Diagnostics)
	// Write sends what makes current show the configured settings, built as
	// the API wants it (MergeSettings). It reports false when it sent nothing:
	// nothing differs or, with an error, the change is refused for that reason.
	Write func(ctx context.Context, current T) (sent bool, err error)
	// Shows reports whether s shows every configured setting.
	Shows func(s T) bool
}

// ApplySettings reads the setting group, writes when it differs from the
// configuration, and reads DSM back until every configured setting shows,
// with Settle's rules for errors and unknown outcomes: a write is never sent
// twice. It returns the last read of DSM and whether state takes it, also after
// a failed write, so that state follows DSM. Without a read, and when Check or
// Write refuses the change, state must keep what it had: nothing on create, so
// the group can still be imported. Errors and warnings go to diags.
func ApplySettings[T any](ctx context.Context, diags *diag.Diagnostics, w SettingsWrite[T]) (T, bool) {
	if w.Lock != nil {
		defer w.Lock()()
	}

	var last T

	current, err := w.Read(ctx)
	if err != nil {
		AddError(diags, "Reading DSM "+w.Kind+" before the change", err)
		return last, false
	}

	last = current

	if w.Check != nil {
		var found diag.Diagnostics

		w.Check(ctx, current, &found)
		diags.Append(found...)

		if found.HasError() {
			return last, false
		}
	}

	sent, err := w.Write(ctx, current)
	if !sent {
		if err != nil {
			AddError(diags, "Writing DSM "+w.Kind, err)
		}

		return last, err == nil
	}

	Settle(ctx, diags, Write{
		Summary: "Writing DSM " + w.Kind,
		Err:     err,
		Budget:  w.Budget,
		Done: func(ctx context.Context) (bool, error) {
			s, err := w.Read(ctx)
			if err != nil {
				return false, err
			}

			last = s

			return w.Shows(s), nil
		},
		NotStored: "DSM acknowledged writing the " + w.Kind + ", but did not show the configured settings within the time allowed. " +
			"State holds what DSM shows; the next plan shows any difference.",
	})

	return last, true
}

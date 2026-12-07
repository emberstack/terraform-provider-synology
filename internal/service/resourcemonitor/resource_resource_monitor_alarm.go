package resourcemonitor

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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmresourcemonitor "github.com/emberstack/terraform-provider-synology/internal/dsm/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const alarmKind = "Resource Monitor alarm"

// metric is one system resource an alarm watches, with DSM's resource code
// and the thresholds Resource Monitor accepts for it.
type metric struct {
	name     string
	resource int64
	min, max int64
}

var metrics = []metric{
	{"cpu", 0, 60, 99},
	{"load_1", 1, 1, 1000},
	{"load_5", 2, 1, 1000},
	{"load_15", 3, 1, 1000},
	{"memory", 4, 1, 99},
	{"gpu", 11, 60, 99},
}

func metricNamed(name string) (metric, bool) {
	i := slices.IndexFunc(metrics, func(m metric) bool { return m.name == name })
	if i < 0 {
		return metric{}, false
	}

	return metrics[i], true
}

func metricOf(resource int64) (metric, bool) {
	i := slices.IndexFunc(metrics, func(m metric) bool { return m.resource == resource })
	if i < 0 {
		return metric{}, false
	}

	return metrics[i], true
}

var severities = map[string]int64{"warning": dsmresourcemonitor.SeverityWarning, "critical": dsmresourcemonitor.SeverityCritical}

func severityName(code int64) (string, bool) {
	for name, c := range severities {
		if c == code {
			return name, true
		}
	}

	return "", false
}

var (
	_ resource.ResourceWithConfigure      = (*alarmResource)(nil)
	_ resource.ResourceWithIdentity       = (*alarmResource)(nil)
	_ resource.ResourceWithImportState    = (*alarmResource)(nil)
	_ resource.ResourceWithValidateConfig = (*alarmResource)(nil)
)

// NewResourceMonitorAlarmResource returns the synology_resource_monitor_alarm
// resource.
func NewResourceMonitorAlarmResource() resource.Resource {
	return &alarmResource{}
}

type alarmResource struct {
	data *kit.ProviderData
}

type alarmModel struct {
	ID        types.String `tfsdk:"id"`
	Metric    types.String `tfsdk:"metric"`
	Threshold types.Int64  `tfsdk:"threshold"`
	Severity  types.String `tfsdk:"severity"`
	Enabled   types.Bool   `tfsdk:"enabled"`
}

type alarmIdentityModel struct {
	ID types.String `tfsdk:"id"`
}

func (r *alarmResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_resource_monitor_alarm"
}

func metricNames() string {
	names := make([]string, 0, len(metrics))
	for _, m := range metrics {
		names = append(names, fmt.Sprintf("`%s` (%d-%d)", m.name, m.min, m.max))
	}

	return strings.Join(names, ", ")
}

func (r *alarmResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Resource Monitor alarm rule on a system resource (Resource Monitor > Settings > Alarm rules): " +
			"DSM notifies when the resource stays above the threshold. Rules have no name: DSM keeps one rule for each metric and severity, " +
			"and refuses a second, and so does the provider; import the existing one instead. " +
			"Rules on services, iSCSI LUNs and volumes are not managed. Import with the rule's id.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's id of the rule, built from what it watches and its severity, such as `0_general_0_0`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"metric": schema.StringAttribute{
				Description: "The system resource watched, with the thresholds DSM accepts for it: " + metricNames() + ". " +
					"`cpu`, `memory` and `gpu` are percentages; `load_1`, `load_5` and `load_15` the load average over 1, 5 and 15 minutes. " +
					"`gpu` needs a model with an NVIDIA GPU. Changing it replaces the rule.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"threshold": schema.Int64Attribute{
				Description: "The value above which DSM alarms, within the metric's range.",
				Required:    true,
			},
			"severity": schema.StringAttribute{
				Description: "`warning` (the default) or `critical`. Changing it replaces the rule.",
				Optional:    true, Computed: true,
				Default:       stringdefault.StaticString("warning"),
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"enabled": schema.BoolAttribute{
				Description: "Whether the rule is on. Defaults to true.",
				Optional:    true, Computed: true,
				Default: booldefault.StaticBool(true),
			},
		},
	}
}

func (r *alarmResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{Description: "DSM's id of the rule.", RequiredForImport: true},
		},
	}
}

func (r *alarmResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *alarmResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config alarmModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.Severity.IsNull() && !config.Severity.IsUnknown() {
		if _, ok := severities[config.Severity.ValueString()]; !ok {
			resp.Diagnostics.AddAttributeError(path.Root("severity"), "Invalid severity", "severity must be `warning` or `critical`.")
		}
	}

	if config.Metric.IsNull() || config.Metric.IsUnknown() {
		return
	}

	m, ok := metricNamed(config.Metric.ValueString())
	if !ok {
		resp.Diagnostics.AddAttributeError(path.Root("metric"), "Invalid metric", "metric must be one of "+metricNames()+".")
		return
	}

	if t := config.Threshold; !t.IsNull() && !t.IsUnknown() && (t.ValueInt64() < m.min || t.ValueInt64() > m.max) {
		resp.Diagnostics.AddAttributeError(path.Root("threshold"), "Threshold out of range",
			fmt.Sprintf("DSM accepts a %s threshold from %d to %d.", m.name, m.min, m.max))
	}
}

func specOf(m alarmModel) dsmresourcemonitor.RuleSpec {
	met, _ := metricNamed(m.Metric.ValueString())

	return dsmresourcemonitor.RuleSpec{
		Type:      dsmresourcemonitor.TypeSystem,
		Service:   dsmresourcemonitor.ServiceGeneral,
		Resource:  met.resource,
		Threshold: m.Threshold.ValueInt64(),
		Severity:  severities[m.Severity.ValueString()],
		Enabled:   m.Enabled.ValueBool(),
	}
}

// shows reports whether rule reads as spec, threshold and enabled flag
// included.
func shows(rule dsmresourcemonitor.Rule, spec dsmresourcemonitor.RuleSpec) bool {
	return rule.Same(spec) && rule.Threshold != nil && *rule.Threshold == spec.Threshold &&
		rule.Enabled != nil && *rule.Enabled == spec.Enabled
}

// modelOf maps a rule to state. A rule the provider does not manage, such as
// one on a service, is an error.
func modelOf(rule dsmresourcemonitor.Rule) (alarmModel, error) {
	notManaged := kit.Problemf("DSM's alarm rule %q is not a rule on a system resource the provider manages; "+
		"manage it in Resource Monitor, and forget it with a removed block (lifecycle { destroy = false })", rule.ID)

	if rule.Type == nil || *rule.Type != dsmresourcemonitor.TypeSystem || rule.Resource == nil || rule.Threshold == nil || rule.Severity == nil {
		return alarmModel{}, notManaged
	}

	m, ok := metricOf(*rule.Resource)
	severity, known := severityName(*rule.Severity)

	if !ok || !known {
		return alarmModel{}, notManaged
	}

	return alarmModel{
		ID:        types.StringValue(rule.ID),
		Metric:    types.StringValue(m.name),
		Threshold: types.Int64Value(*rule.Threshold),
		Severity:  types.StringValue(severity),
		Enabled:   types.BoolPointerValue(rule.Enabled),
	}, nil
}

func setAlarmState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, rule dsmresourcemonitor.Rule, diags *diag.Diagnostics) {
	m, err := modelOf(rule)
	if err != nil {
		kit.AddError(diags, "Reading DSM "+alarmKind, err)
		return
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, alarmIdentityModel{ID: m.ID})...)
	}
}

// validRuleID reports whether id can be a rule id: DSM builds it from the
// rule's type, service, resource and severity, such as "0_general_0_0".
func validRuleID(id string) bool {
	return id != "" && strings.TrimSpace(id) == id && !strings.ContainsAny(id, " /")
}

func existsDetail(id string) string {
	return fmt.Sprintf("DSM already has alarm rule %q for this metric and severity, and keeps one rule for each. "+
		"Import it with an import block (id = %q) instead of creating it.", id, id)
}

func (r *alarmResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan alarmModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	spec := specOf(plan)

	defer dsm.Serialize(c, dsmresourcemonitor.RulesLock)()

	before, err := dsmresourcemonitor.ListRules(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM alarm rules before create", err)
		return
	}

	known := make([]string, 0, len(before))

	for _, rule := range before {
		if rule.Same(spec) {
			resp.Diagnostics.AddError("DSM "+alarmKind+" already exists", existsDetail(rule.ID))
			return
		}

		known = append(known, rule.ID)
	}

	writeErr := dsmresourcemonitor.CreateRule(ctx, c, spec)

	switch {
	case client.ErrorCode(writeErr) == dsmresourcemonitor.CodeRuleExists:
		resp.Diagnostics.AddError("DSM "+alarmKind+" already exists",
			"DSM refused the rule: another rule for the same metric and severity appeared. Import it instead of creating it.")

		return
	case writeErr != nil && !client.OutcomeUnknown(writeErr):
		kit.AddError(&resp.Diagnostics, "Creating DSM "+alarmKind, writeErr)
		return
	}

	// The reply never names the new rule: it is the one rule like the
	// configuration that was not there before.
	var created *dsmresourcemonitor.Rule

	_, readErr := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		rules, err := dsmresourcemonitor.ListRules(ctx, c)
		if err != nil {
			return false, err
		}

		for i, rule := range rules {
			if !slices.Contains(known, rule.ID) && rule.Same(spec) {
				created = &rules[i]
				return true, nil
			}
		}

		return false, nil
	})

	switch {
	case created == nil && readErr != nil:
		if writeErr != nil {
			kit.AddError(&resp.Diagnostics, "Creating DSM "+alarmKind, writeErr)
			return
		}

		kit.CreatedUnread(&resp.Diagnostics, alarmKind, metricLabel(plan), readErr)
	case created == nil && writeErr != nil:
		kit.AddError(&resp.Diagnostics, "Creating DSM "+alarmKind, writeErr)
	case created == nil:
		resp.Diagnostics.AddError("DSM accepted the change, but did not show it",
			"DSM acknowledged creating the alarm rule, but no new rule like it appeared within the time allowed. Nothing was saved to state.")
	case writeErr != nil:
		setAlarmState(ctx, &resp.State, resp.Identity, *created, &resp.Diagnostics)
		kit.LostReply(&resp.Diagnostics, alarmKind, created.ID, false)
	default:
		setAlarmState(ctx, &resp.State, resp.Identity, *created, &resp.Diagnostics)

		if !shows(*created, spec) {
			kit.NotStored(&resp.Diagnostics, alarmKind, "threshold or enabled flag", false)
		}
	}
}

func metricLabel(m alarmModel) string {
	return fmt.Sprintf("%s above %d", m.Metric.ValueString(), m.Threshold.ValueInt64())
}

func (r *alarmResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state alarmModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()

	rule, found, err := dsmresourcemonitor.FindRule(ctx, r.data.Client, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+alarmKind, err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	setAlarmState(ctx, &resp.State, resp.Identity, rule, &resp.Diagnostics)
}

func (r *alarmResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state alarmModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()
	spec := specOf(plan)

	defer dsm.Serialize(c, dsmresourcemonitor.RulesLock)()

	rules, err := dsmresourcemonitor.ListRules(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+alarmKind+" before update", err)
		return
	}

	if !slices.ContainsFunc(rules, func(rule dsmresourcemonitor.Rule) bool { return rule.ID == id }) {
		resp.Diagnostics.AddError("DSM "+alarmKind+" is gone",
			fmt.Sprintf("Alarm rule %q was deleted outside Terraform. Refresh to plan creating it again.", id))

		return
	}

	for _, rule := range rules {
		if rule.ID != id && rule.Same(spec) {
			resp.Diagnostics.AddError("DSM "+alarmKind+" already exists", existsDetail(rule.ID))
			return
		}
	}

	var last dsmresourcemonitor.Rule

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM " + alarmKind,
		Err:     dsmresourcemonitor.UpdateRule(ctx, c, id, spec),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			rule, found, err := dsmresourcemonitor.FindRule(ctx, c, id)
			if err != nil || !found {
				return false, err
			}

			last = rule

			return shows(rule, spec), nil
		},
		NotStored: "DSM acknowledged the change to the alarm rule, but did not show it within the time allowed. State keeps what DSM shows.",
	})

	if last.ID == id {
		setAlarmState(ctx, &resp.State, resp.Identity, last, &resp.Diagnostics)
	}
}

func (r *alarmResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state alarmModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	defer dsm.Serialize(c, dsmresourcemonitor.RulesLock)()

	_, found, err := dsmresourcemonitor.FindRule(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+alarmKind+" before delete", err)
		return
	}

	if !found {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM " + alarmKind,
		Err:     dsmresourcemonitor.DeleteRules(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmresourcemonitor.FindRule(ctx, c, id)
			return !found, err
		},
		NotStored: "DSM acknowledged deleting the alarm rule, but still lists it.",
	})
}

func (r *alarmResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID

	if id == "" && req.Identity != nil {
		var identity alarmIdentityModel

		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		id = identity.ID.ValueString()
	}

	if !validRuleID(id) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Import an alarm rule by DSM's id for it, such as \"0_general_0_0\"; got %q.", id))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(id))...)

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, alarmIdentityModel{ID: types.StringValue(id)})...)
	}
}

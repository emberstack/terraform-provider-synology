package security

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const advisorGroup = "security_advisor"

var (
	_ resource.ResourceWithConfigure      = (*securityAdvisorResource)(nil)
	_ resource.ResourceWithIdentity       = (*securityAdvisorResource)(nil)
	_ resource.ResourceWithImportState    = (*securityAdvisorResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*securityAdvisorResource)(nil)
	_ resource.ResourceWithValidateConfig = (*securityAdvisorResource)(nil)
)

// NewSecurityAdvisorResource returns the synology_security_advisor resource.
func NewSecurityAdvisorResource() resource.Resource {
	return &securityAdvisorResource{}
}

type securityAdvisorResource struct {
	data *kit.ProviderData
}

type advisorModel struct {
	ID               types.String `tfsdk:"id"`
	Baseline         types.String `tfsdk:"baseline"`
	ScheduleEnabled  types.Bool   `tfsdk:"schedule_enabled"`
	ScheduleWeekdays types.Set    `tfsdk:"schedule_weekdays"`
	ScheduleHour     types.Int64  `tfsdk:"schedule_hour"`
	ScheduleMinute   types.Int64  `tfsdk:"schedule_minute"`
	DailyReport      types.Bool   `tfsdk:"daily_report"`
	MonthlyReport    types.Bool   `tfsdk:"monthly_report"`
	ReportLocation   types.String `tfsdk:"report_location"`
}

func (r *securityAdvisorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_advisor"
}

func (r *securityAdvisorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Security Advisor's settings (Security Advisor > Advanced): the baseline, the scan schedule and the " +
			"report settings. DSM keeps the schedule in a Task Scheduler task of its own, which the provider " +
			"changes only through Security Advisor. The provider never starts or stops a scan, " +
			"and does not choose the custom checklist's items. " + kit.SettingsDescription(advisorGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(advisorGroup),
			"baseline": stringSetting("The checklist scans run: `home` (home and personal use), `company` (work and business) or " +
				"`custom` (the items chosen in Security Advisor). When the provider changes it, DSM resets the custom checklist's " +
				"real-time checks: abnormal sign-in detection goes off and its learning period starts again."),
			"schedule_enabled": boolSetting("Whether Security Advisor scans on a schedule."),
			"schedule_weekdays": schema.SetAttribute{
				Description:   "The days the scheduled scan runs, 0 for Sunday to 6 for Saturday. DSM also stores a schedule without a day.",
				ElementType:   types.Int64Type,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Set{kit.KeepUnset()},
			},
			"schedule_hour":   intSetting("The hour the scheduled scan starts, 0 to 23, in DSM's time zone."),
			"schedule_minute": intSetting("The minute the scheduled scan starts, 0 to 59."),
			"daily_report":    boolSetting("Whether Security Advisor writes a daily report to `report_location`."),
			"monthly_report":  boolSetting("Whether Security Advisor writes a monthly report to `report_location`."),
			"report_location": stringSetting("The folder reports go to, as Security Advisor shows it: a shared folder and an " +
				"optional path inside it, without a leading slash, such as `docs/reports`. Empty when none is chosen."),
		},
	}
}

func (r *securityAdvisorResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(advisorGroup)
}

func (r *securityAdvisorResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// weekdays returns the days in set, sorted, or nil when set is null or
// unknown. Every day must be known, as at apply time.
func weekdays(ctx context.Context, set types.Set, diags *diag.Diagnostics) []int64 {
	if !kit.Known(set) {
		return nil
	}

	days := []int64{}
	diags.Append(set.ElementsAs(ctx, &days, false)...)
	slices.Sort(days)

	return days
}

// checkWeekdays checks the days of set that are known.
func checkWeekdays(d *diag.Diagnostics, set types.Set) {
	attribute := path.Root("schedule_weekdays")

	for _, v := range set.Elements() {
		day, ok := v.(types.Int64)
		if !ok || day.IsUnknown() {
			continue
		}

		if day.IsNull() || day.ValueInt64() < 0 || day.ValueInt64() > 6 {
			d.AddAttributeError(attribute, "Invalid schedule_weekdays", "Days are 0 (Sunday) to 6 (Saturday).")
			return
		}
	}
}

func (r *securityAdvisorResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m advisorModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	d := &resp.Diagnostics

	if kit.Known(m.Baseline) && !slices.Contains(dsmsecurity.Baselines, m.Baseline.ValueString()) {
		d.AddAttributeError(path.Root("baseline"), "Invalid baseline",
			"DSM has the baselines "+strings.Join(quoteAll(dsmsecurity.Baselines), ", ")+".")
	}

	kit.CheckBetween(d, path.Root("schedule_hour"), kit.Int64Ptr(m.ScheduleHour), 0, 23)
	kit.CheckBetween(d, path.Root("schedule_minute"), kit.Int64Ptr(m.ScheduleMinute), 0, 59)
	checkWeekdays(d, m.ScheduleWeekdays)

	if kit.Known(m.ReportLocation) && strings.HasPrefix(m.ReportLocation.ValueString(), "/") {
		d.AddAttributeError(path.Root("report_location"), "Invalid report_location",
			"Give the folder as Security Advisor shows it, starting with the shared folder's name, without a leading slash.")
	}
}

// ModifyPlan plans every setting the configuration leaves unset as unknown
// when an update is due: the apply reads DSM back, and DSM may have changed
// since the plan. A plan with nothing to do stays empty.
func (r *securityAdvisorResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	var config, plan advisorModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	unknownWhenUnset(config.Baseline, &plan.Baseline, types.StringUnknown())
	unknownWhenUnset(config.ScheduleEnabled, &plan.ScheduleEnabled, types.BoolUnknown())
	unknownWhenUnset(config.ScheduleWeekdays, &plan.ScheduleWeekdays, types.SetUnknown(types.Int64Type))
	unknownWhenUnset(config.ScheduleHour, &plan.ScheduleHour, types.Int64Unknown())
	unknownWhenUnset(config.ScheduleMinute, &plan.ScheduleMinute, types.Int64Unknown())
	unknownWhenUnset(config.DailyReport, &plan.DailyReport, types.BoolUnknown())
	unknownWhenUnset(config.MonthlyReport, &plan.MonthlyReport, types.BoolUnknown())
	unknownWhenUnset(config.ReportLocation, &plan.ReportLocation, types.StringUnknown())

	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func unknownWhenUnset[T attr.Value](config T, plan *T, unknown T) {
	if config.IsNull() {
		*plan = unknown
	}
}

func advisorState(ctx context.Context, a dsmsecurity.Advisor, diags *diag.Diagnostics) advisorModel {
	days := types.SetNull(types.Int64Type)
	if a.Weekdays != nil {
		v, d := types.SetValueFrom(ctx, types.Int64Type, a.Weekdays)
		diags.Append(d...)
		days = v
	}

	return advisorModel{
		ID:               types.StringValue(advisorGroup),
		Baseline:         types.StringPointerValue(a.Baseline),
		ScheduleEnabled:  types.BoolPointerValue(a.ScheduleEnabled),
		ScheduleWeekdays: days,
		ScheduleHour:     types.Int64PointerValue(a.Hour),
		ScheduleMinute:   types.Int64PointerValue(a.Minute),
		DailyReport:      types.BoolPointerValue(a.DailyReport),
		MonthlyReport:    types.BoolPointerValue(a.MonthlyReport),
		ReportLocation:   types.StringPointerValue(a.ReportLocation),
	}
}

// advisorWant is the configuration; nil fields are not configured.
type advisorWant struct {
	baseline       *string
	enabled        *bool
	days           []int64
	hour, minute   *int64
	daily, monthly *bool
	location       *string
}

func (w advisorWant) scheduleDiffers(a dsmsecurity.Advisor) bool {
	return kit.Differs(w.enabled, a.ScheduleEnabled) || kit.Differs(w.hour, a.Hour) || kit.Differs(w.minute, a.Minute) ||
		(w.days != nil && !slices.Equal(w.days, a.Weekdays))
}

func (w advisorWant) baselineDiffers(a dsmsecurity.Advisor) bool {
	return kit.Differs(w.baseline, a.Baseline)
}

func (w advisorWant) confDiffers(a dsmsecurity.Advisor) bool {
	return kit.Differs(w.daily, a.DailyReport) || kit.Differs(w.monthly, a.MonthlyReport) || kit.Differs(w.location, a.ReportLocation)
}

func (w advisorWant) shows(a dsmsecurity.Advisor) bool {
	return !w.baselineDiffers(a) && !w.scheduleDiffers(a) && !w.confDiffers(a)
}

// firstSet is what want points at, or have when want is nil.
func firstSet[T any](want, have *T) T {
	if want != nil {
		return *want
	}

	return dsm.Deref(have)
}

// check refuses a write of the scan settings while DSM does not say which
// Task Scheduler task holds the schedule: every such write carries it.
func (w advisorWant) check(_ context.Context, current dsmsecurity.Advisor, diags *diag.Diagnostics) {
	if (w.baselineDiffers(current) || w.scheduleDiffers(current)) && current.TaskID == nil {
		diags.AddError("Security Advisor's schedule cannot be changed",
			"DSM did not report the Task Scheduler task that holds Security Advisor's schedule, and every write of the baseline or "+
				"the schedule must name it. Nothing was sent.")
	}
}

// write sends what differs. DSM takes a new baseline in two writes, with the
// report settings and with the scan settings, and shows only the second:
// that one goes last, so that when either fails the baseline still differs
// and the next apply sends both again. The scan settings go whole, with DSM's
// task id; the baseline among them only when it differs, since any write of
// it resets the custom checklist's real-time checks.
func (w advisorWant) write(ctx context.Context, c *client.Client, current dsmsecurity.Advisor) (bool, error) {
	if w.shows(current) {
		return false, nil
	}

	var baseline *string
	if w.baselineDiffers(current) {
		baseline = w.baseline
	}

	if baseline != nil || w.confDiffers(current) {
		conf := dsmsecurity.AdvisorConf{Baseline: baseline}
		if kit.Differs(w.daily, current.DailyReport) {
			conf.DailyReport = w.daily
		}

		if kit.Differs(w.monthly, current.MonthlyReport) {
			conf.MonthlyReport = w.monthly
		}

		if kit.Differs(w.location, current.ReportLocation) {
			conf.ReportLocation = w.location
		}

		if err := dsmsecurity.SetAdvisorConf(ctx, c, conf); err != nil {
			return true, err
		}
	}

	if baseline == nil && !w.scheduleDiffers(current) {
		return true, nil
	}

	days := w.days
	if days == nil {
		days = current.Weekdays
	}

	return true, dsmsecurity.SetScan(ctx, c, baseline, &dsmsecurity.Schedule{
		Enabled: firstSet(w.enabled, current.ScheduleEnabled), Weekdays: days, Hour: firstSet(w.hour, current.Hour),
		Minute: firstSet(w.minute, current.Minute), TaskID: dsm.Deref(current.TaskID),
	})
}

func (r *securityAdvisorResource) apply(ctx context.Context, config advisorModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	days := weekdays(ctx, config.ScheduleWeekdays, diags)
	if diags.HasError() {
		return
	}

	w := advisorWant{
		baseline: kit.StringPtr(config.Baseline), enabled: kit.BoolPtr(config.ScheduleEnabled), days: days,
		hour: kit.Int64Ptr(config.ScheduleHour), minute: kit.Int64Ptr(config.ScheduleMinute),
		daily: kit.BoolPtr(config.DailyReport), monthly: kit.BoolPtr(config.MonthlyReport), location: kit.StringPtr(config.ReportLocation),
	}
	c := r.data.Client

	a, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmsecurity.Advisor]{
		Kind:   "Security Advisor settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, advisorGroup) },
		Read:   func(ctx context.Context) (dsmsecurity.Advisor, error) { return dsmsecurity.GetAdvisor(ctx, c) },
		Check:  w.check,
		Write:  func(ctx context.Context, cur dsmsecurity.Advisor) (bool, error) { return w.write(ctx, c, cur) },
		Shows:  w.shows,
	})
	if !ok {
		return
	}

	m := advisorState(ctx, a, diags)
	diags.Append(state.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, identity, advisorGroup, diags)
}

func (r *securityAdvisorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config advisorModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *securityAdvisorResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	a, err := dsmsecurity.GetAdvisor(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Security Advisor settings", err)
		return
	}

	m := advisorState(ctx, a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, advisorGroup, &resp.Diagnostics)
}

func (r *securityAdvisorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config advisorModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *securityAdvisorResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *securityAdvisorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, advisorGroup, req, resp)
}

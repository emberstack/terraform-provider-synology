package security

import (
	"context"
	"slices"
	"strings"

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
	_ resource.ResourceWithConfigure      = (*advisorResource)(nil)
	_ resource.ResourceWithIdentity       = (*advisorResource)(nil)
	_ resource.ResourceWithImportState    = (*advisorResource)(nil)
	_ resource.ResourceWithValidateConfig = (*advisorResource)(nil)
)

// NewSecurityAdvisorResource returns the synology_security_advisor resource.
func NewSecurityAdvisorResource() resource.Resource {
	return &advisorResource{}
}

type advisorResource struct {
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

func (r *advisorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_advisor"
}

func (r *advisorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Security Advisor's settings (Security Advisor > Advanced): the scan schedule and the report settings, " +
			"and the baseline in force (read only). DSM keeps the schedule in a Task Scheduler task of its own, which the provider " +
			"changes only through Security Advisor. The provider never starts or stops a scan, " +
			"and does not choose the custom checklist's items. " + kit.SettingsDescription(advisorGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(advisorGroup),
			"baseline": schema.StringAttribute{
				Description: "The checklist scans run, as DSM shows it: `home` (home and personal use), `company` (work and " +
					"business) or `custom` (the items chosen in Security Advisor). Read only: a write of the baseline makes DSM " +
					"reset the custom checklist's real-time checks, so the provider never writes it; choose it in Security Advisor.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{kit.KeepUnset()},
			},
			"schedule_enabled": boolSetting("Whether Security Advisor scans on a schedule."),
			"schedule_weekdays": schema.SetAttribute{
				Description:   "The days the scheduled scan runs, 0 for Sunday to 6 for Saturday.",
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

func (r *advisorResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(advisorGroup)
}

func (r *advisorResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func weekdays(ctx context.Context, set types.Set, diags *diag.Diagnostics) ([]int64, bool) {
	if !known(set) {
		return nil, false
	}

	var days []int64
	diags.Append(set.ElementsAs(ctx, &days, false)...)
	slices.Sort(days)

	return days, true
}

func (r *advisorResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m advisorModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	d := &resp.Diagnostics

	checkRange(d, "schedule_hour", m.ScheduleHour, 0, 23)
	checkRange(d, "schedule_minute", m.ScheduleMinute, 0, 59)

	if days, ok := weekdays(ctx, m.ScheduleWeekdays, d); ok {
		if len(days) == 0 && len(m.ScheduleWeekdays.Elements()) == 0 {
			d.AddAttributeError(path.Root("schedule_weekdays"), "Empty schedule_weekdays", "A schedule runs on at least one day.")
		}

		for _, day := range days {
			if day < 0 || day > 6 {
				d.AddAttributeError(path.Root("schedule_weekdays"), "Invalid schedule_weekdays", "Days are 0 (Sunday) to 6 (Saturday).")
				break
			}
		}
	}

	if known(m.ReportLocation) && strings.HasPrefix(m.ReportLocation.ValueString(), "/") {
		d.AddAttributeError(path.Root("report_location"), "Invalid report_location",
			"Give the folder as Security Advisor shows it, starting with the shared folder's name, without a leading slash.")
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
	enabled        *bool
	days           []int64
	hour, minute   *int64
	daily, monthly *bool
	location       *string
}

func (w advisorWant) scheduleDiffers(a dsmsecurity.Advisor) bool {
	return differs(w.enabled, a.ScheduleEnabled) || differs(w.hour, a.Hour) || differs(w.minute, a.Minute) ||
		(w.days != nil && !slices.Equal(w.days, a.Weekdays))
}

func (w advisorWant) confDiffers(a dsmsecurity.Advisor) bool {
	return differs(w.daily, a.DailyReport) || differs(w.monthly, a.MonthlyReport) || differs(w.location, a.ReportLocation)
}

func (w advisorWant) shows(a dsmsecurity.Advisor) bool {
	return !w.scheduleDiffers(a) && !w.confDiffers(a)
}

func or[T any](want *T, have *T) T {
	if want != nil {
		return *want
	}

	var zero T
	if have != nil {
		return *have
	}

	return zero
}

// write sends what differs: the schedule whole with DSM's task id, and the
// report settings that differ. The baseline is never written.
func (w advisorWant) write(ctx context.Context, c *client.Client, cur dsmsecurity.Advisor) (bool, error) {
	schedule := w.scheduleDiffers(cur)
	conf := w.confDiffers(cur)

	if !schedule && !conf {
		return false, nil
	}

	if schedule {
		if cur.TaskID == nil {
			return true, kit.Problemf("DSM did not report the Task Scheduler task that holds Security Advisor's schedule, so the schedule cannot be changed")
		}

		days := w.days
		if days == nil {
			days = cur.Weekdays
		}

		s := dsmsecurity.Schedule{
			Enabled: or(w.enabled, cur.ScheduleEnabled), Weekdays: days, Hour: or(w.hour, cur.Hour), Minute: or(w.minute, cur.Minute),
			TaskID: *cur.TaskID,
		}

		if err := dsmsecurity.SetScan(ctx, c, nil, &s); err != nil {
			return true, err
		}
	}

	if conf {
		var write dsmsecurity.AdvisorConf
		if differs(w.daily, cur.DailyReport) {
			write.DailyReport = w.daily
		}

		if differs(w.monthly, cur.MonthlyReport) {
			write.MonthlyReport = w.monthly
		}

		if differs(w.location, cur.ReportLocation) {
			write.ReportLocation = w.location
		}

		if err := dsmsecurity.SetAdvisorConf(ctx, c, write); err != nil {
			return true, err
		}
	}

	return true, nil
}

func (r *advisorResource) apply(ctx context.Context, config advisorModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	days, _ := weekdays(ctx, config.ScheduleWeekdays, diags)
	if diags.HasError() {
		return
	}

	w := advisorWant{
		enabled: boolPtr(config.ScheduleEnabled), days: days,
		hour: int64Ptr(config.ScheduleHour), minute: int64Ptr(config.ScheduleMinute),
		daily: boolPtr(config.DailyReport), monthly: boolPtr(config.MonthlyReport), location: stringPtr(config.ReportLocation),
	}
	c := r.data.Client

	a, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmsecurity.Advisor]{
		Kind:   "Security Advisor settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, advisorGroup) },
		Read:   func(ctx context.Context) (dsmsecurity.Advisor, error) { return dsmsecurity.GetAdvisor(ctx, c) },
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

func (r *advisorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config advisorModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *advisorResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	a, err := dsmsecurity.GetAdvisor(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Security Advisor settings", err)
		return
	}

	m := advisorState(ctx, a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, advisorGroup, &resp.Diagnostics)
}

func (r *advisorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config advisorModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *advisorResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *advisorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, advisorGroup, req, resp)
}

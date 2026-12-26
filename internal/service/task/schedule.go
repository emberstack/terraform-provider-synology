package task

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// scheduleModel is the schedule block of synology_task_scheduled_script.
type scheduleModel struct {
	Frequency          types.String `tfsdk:"frequency"`
	DaysOfWeek         types.Set    `tfsdk:"days_of_week"`
	WeeksOfMonth       types.Set    `tfsdk:"weeks_of_month"`
	Date               types.String `tfsdk:"date"`
	DateRepeat         types.String `tfsdk:"date_repeat"`
	Hour               types.Int64  `tfsdk:"hour"`
	Minute             types.Int64  `tfsdk:"minute"`
	RepeatEveryMinutes types.Int64  `tfsdk:"repeat_every_minutes"`
	RepeatEveryHours   types.Int64  `tfsdk:"repeat_every_hours"`
	RepeatUntilHour    types.Int64  `tfsdk:"repeat_until_hour"`
}

var scheduleAttrTypes = map[string]attr.Type{
	"frequency":            types.StringType,
	"days_of_week":         types.SetType{ElemType: types.StringType},
	"weeks_of_month":       types.SetType{ElemType: types.StringType},
	"date":                 types.StringType,
	"date_repeat":          types.StringType,
	"hour":                 types.Int64Type,
	"minute":               types.Int64Type,
	"repeat_every_minutes": types.Int64Type,
	"repeat_every_hours":   types.Int64Type,
	"repeat_until_hour":    types.Int64Type,
}

func scheduleAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Description: "When the task runs, as Task Scheduler's Schedule tab sets it. DSM's own clock and time zone apply.",
		Required:    true,
		Attributes: map[string]schema.Attribute{
			"frequency": schema.StringAttribute{
				Description: "`daily`; `weekly` or `monthly` on `days_of_week`; or `date`: on `date`, repeated by `date_repeat`.",
				Required:    true,
			},
			"days_of_week": schema.SetAttribute{
				Description: "Days the task runs: `sunday` to `saturday`. Required with `weekly` and `monthly`, not allowed otherwise; never empty.",
				Optional:    true,
				ElementType: types.StringType,
			},
			"weeks_of_month": schema.SetAttribute{
				Description: "Weeks of the month the task runs on `days_of_week`: `first`, `second`, `third`, `fourth`, `fifth` or " +
					"`last`. Required with `monthly`, not allowed otherwise; never empty.",
				Optional:    true,
				ElementType: types.StringType,
			},
			"date": schema.StringAttribute{
				Description: "Date of the first run, such as `2027-01-31`. Required with `date`, not allowed otherwise.",
				Optional:    true,
			},
			"date_repeat": schema.StringAttribute{
				Description: "How a `date` schedule repeats: `none`, `monthly`, `every_3_months`, `every_6_months` or `yearly`. " +
					"Defaults to `none`, the only value for the other frequencies.",
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("none"),
			},
			"hour": schema.Int64Attribute{
				Description: "Hour of the first run on each day, 0 to 23 in DSM's UI. DSM stores larger numbers of a schedule unchecked; none may be negative.",
				Required:    true,
			},
			"minute": schema.Int64Attribute{
				Description: "Minute of the first run. DSM's UI starts the repeats of `repeat_every_minutes` on the hour, minute 0. Defaults to 0.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
			},
			"repeat_every_minutes": schema.Int64Attribute{
				Description: "Run again every this many minutes from `hour` until `repeat_until_hour`. DSM's UI offers 1, 5, 10, 15, " +
					"20 and 30, and either this or `repeat_every_hours`. Defaults to 0, no repeat.",
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(0),
			},
			"repeat_every_hours": schema.Int64Attribute{
				Description: "Run again every this many hours from `hour` until `repeat_until_hour`. DSM's UI offers either this or " +
					"`repeat_every_minutes`. Defaults to 0, no repeat.",
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(0),
			},
			"repeat_until_hour": schema.Int64Attribute{
				Description: "Last hour a repeat runs in. With `repeat_every_hours`, DSM's UI offers the repeat hours only: `hour` plus " +
					"a multiple of it. Not before `hour`: DSM would store `hour` instead. Required with a repeat, not allowed without.",
				Optional: true,
			},
		},
	}
}

// scheduleFrom reads a schedule block. Unset attributes take their defaults,
// as in a configuration, which has no defaults applied. It reports false
// while any part is unknown.
func scheduleFrom(ctx context.Context, v types.Object) (dsmtask.Schedule, bool, diag.Diagnostics) {
	var s dsmtask.Schedule

	if !kit.Known(v) {
		return s, false, nil
	}

	var m scheduleModel

	diags := v.As(ctx, &m, basetypes.ObjectAsOptions{})
	if diags.HasError() {
		return s, false, diags
	}

	known := true

	str := func(v types.String, def string) string {
		if v.IsUnknown() {
			known = false
		}

		if !kit.Known(v) {
			return def
		}

		return v.ValueString()
	}

	num := func(v types.Int64) int64 {
		if v.IsUnknown() {
			known = false
		}

		return v.ValueInt64()
	}

	set := func(v types.Set) []string {
		if v.IsUnknown() {
			known = false
			return nil
		}

		var out []string

		for _, e := range v.Elements() {
			s, ok := e.(types.String)
			if !ok || s.IsUnknown() {
				known = false
				continue
			}

			out = append(out, s.ValueString())
		}

		return out
	}

	s = dsmtask.Schedule{
		Frequency:       str(m.Frequency, ""),
		DaysOfWeek:      set(m.DaysOfWeek),
		WeeksOfMonth:    set(m.WeeksOfMonth),
		Date:            str(m.Date, ""),
		DateRepeat:      str(m.DateRepeat, "none"),
		Hour:            num(m.Hour),
		Minute:          num(m.Minute),
		RepeatMinutes:   num(m.RepeatEveryMinutes),
		RepeatHours:     num(m.RepeatEveryHours),
		RepeatUntilHour: num(m.RepeatUntilHour),
	}

	// Without a repeat, the until hour is the first hour; with one it is
	// required.
	repeat := s.RepeatMinutes != 0 || s.RepeatHours != 0
	switch {
	case repeat && m.RepeatUntilHour.IsNull():
		diags.AddAttributeError(path.Root("schedule").AtName("repeat_until_hour"), "Missing repeat_until_hour",
			"Set repeat_until_hour together with repeat_every_minutes or repeat_every_hours.")
	case !repeat && kit.Known(m.RepeatUntilHour):
		diags.AddAttributeError(path.Root("schedule").AtName("repeat_until_hour"), "repeat_until_hour without a repeat",
			"repeat_until_hour applies with repeat_every_minutes or repeat_every_hours only.")
	case !repeat:
		s.RepeatUntilHour = 0
	}

	return s, known, diags
}

// checkSchedule reports every problem of a configured schedule.
func checkSchedule(ctx context.Context, v types.Object) diag.Diagnostics {
	diags := checkEmpty(ctx, v)

	s, known, d := scheduleFrom(ctx, v)
	if diags.Append(d...); !known || diags.HasError() {
		return diags
	}

	for _, p := range s.Validate() {
		diags.AddAttributeError(path.Root("schedule").AtName(p.Attribute), "Invalid schedule", p.Attribute+" "+p.Message+".")
	}

	return diags
}

// checkEmpty refuses an empty set or date in a schedule block: DSM keeps no
// empty value apart from none, so it would read back as null.
func checkEmpty(ctx context.Context, v types.Object) diag.Diagnostics {
	var diags diag.Diagnostics

	if !kit.Known(v) {
		return diags
	}

	var m scheduleModel
	if diags.Append(v.As(ctx, &m, basetypes.ObjectAsOptions{})...); diags.HasError() {
		return diags
	}

	for _, s := range []struct {
		name string
		set  types.Set
	}{{"days_of_week", m.DaysOfWeek}, {"weeks_of_month", m.WeeksOfMonth}} {
		if kit.Known(s.set) && len(s.set.Elements()) == 0 {
			diags.AddAttributeError(path.Root("schedule").AtName(s.name), "Invalid schedule", s.name+" must not be empty: list a value, or leave it unset.")
		}
	}

	if kit.Known(m.Date) && m.Date.ValueString() == "" {
		diags.AddAttributeError(path.Root("schedule").AtName("date"), "Invalid schedule", "date must not be empty: set a date, or leave it unset.")
	}

	return diags
}

// scheduleValue is the state of a schedule DSM holds.
func scheduleValue(s dsmtask.Schedule) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics

	strSet := func(values []string) types.Set {
		if len(values) == 0 {
			return types.SetNull(types.StringType)
		}

		elems := make([]attr.Value, 0, len(values))
		for _, v := range values {
			elems = append(elems, types.StringValue(v))
		}

		set, d := types.SetValue(types.StringType, elems)
		diags.Append(d...)

		return set
	}

	date := types.StringNull()
	if s.Frequency == dsmtask.FrequencyDate {
		date = types.StringValue(s.Date)
	}

	until := types.Int64Null()
	if s.RepeatMinutes != 0 || s.RepeatHours != 0 {
		until = types.Int64Value(s.RepeatUntilHour)
	}

	obj, d := types.ObjectValue(scheduleAttrTypes, map[string]attr.Value{
		"frequency":            types.StringValue(s.Frequency),
		"days_of_week":         strSet(s.DaysOfWeek),
		"weeks_of_month":       strSet(s.WeeksOfMonth),
		"date":                 date,
		"date_repeat":          types.StringValue(s.DateRepeat),
		"hour":                 types.Int64Value(s.Hour),
		"minute":               types.Int64Value(s.Minute),
		"repeat_every_minutes": types.Int64Value(s.RepeatMinutes),
		"repeat_every_hours":   types.Int64Value(s.RepeatHours),
		"repeat_until_hour":    until,
	})
	diags.Append(d...)

	return obj, diags
}

package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const scrubbingGroup = "scrubbing"

var (
	_ resource.ResourceWithConfigure      = (*storageScrubbingScheduleResource)(nil)
	_ resource.ResourceWithIdentity       = (*storageScrubbingScheduleResource)(nil)
	_ resource.ResourceWithImportState    = (*storageScrubbingScheduleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*storageScrubbingScheduleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*storageScrubbingScheduleResource)(nil)
)

// NewStorageScrubbingScheduleResource returns the
// synology_storage_scrubbing_schedule resource.
func NewStorageScrubbingScheduleResource() resource.Resource {
	return &storageScrubbingScheduleResource{}
}

type storageScrubbingScheduleResource struct {
	data *kit.ProviderData
}

type scrubbingModel struct {
	ID              types.String `tfsdk:"id"`
	Enabled         types.Bool   `tfsdk:"enabled"`
	IntervalMonths  types.Int64  `tfsdk:"interval_months"`
	StartTime       types.String `tfsdk:"start_time"`
	LimitRunTime    types.Bool   `tfsdk:"limit_run_time"`
	RunWindow       types.Map    `tfsdk:"run_window"`
	Spaces          types.List   `tfsdk:"spaces"`
	NextRun         types.String `tfsdk:"next_run"`
	AvailableSpaces types.List   `tfsdk:"available_spaces"`
}

// spaceType is an available_spaces item.
var spaceType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"space_path": types.StringType,
	"volumes":    types.ListType{ElemType: types.StringType},
}}

// scrubbing is what the resource reads: the schedule and the spaces DSM can
// scrub on it.
type scrubbing struct {
	schedule dsmstorage.Scrubbing
	spaces   []dsmstorage.Space
}

func (r *storageScrubbingScheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_scrubbing_schedule"
}

func (r *storageScrubbingScheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The data scrubbing schedule (Storage Manager > Storage > Global Settings > Data Scrubbing): whether DSM scrubs " +
			"storage spaces on a schedule, how often, which spaces in which order, and in which hours. A change of `enabled`, " +
			"`interval_months`, `start_time` or `spaces` restarts the schedule from `start_time`, as Storage Manager does when a " +
			"schedule is saved: when that time has passed, DSM may start scrubbing at the next hour the run window allows, so set " +
			"a `start_time` ahead to avoid a run now. A change of `limit_run_time` or `run_window` alone keeps the planned run. " +
			"Scrubbing reads every disk of a space and slows it while it runs. " + kit.SettingsDescription(scrubbingGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(scrubbingGroup),
			"enabled": schema.BoolAttribute{
				Description: "Whether DSM scrubs on the schedule. Turning it on needs `interval_months` and `start_time`, unless DSM has " +
					"them already. DSM keeps `interval_months`, `start_time`, `limit_run_time` and new `run_window` hours only while the " +
					"schedule is on: turning it off clears the first three, and setting them on a schedule that stays off is refused.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"interval_months": schema.Int64Attribute{
				Description:   "Months between runs: 1, 3, 6 or 12. Null while DSM has never had a schedule.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{kit.KeepUnset()},
			},
			"start_time": schema.StringAttribute{
				Description: "When the schedule starts counting, as an RFC 3339 time, such as `2027-01-03T01:00:00Z`; runs repeat " +
					"every `interval_months` from it. Null while DSM has never had one.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{kit.KeepUnset()},
			},
			"limit_run_time": schema.BoolAttribute{
				Description:   "Whether scrubbing runs only in the hours of `run_window`, pausing outside them. False lets it run until done.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"run_window": runWindowAttribute("Hours scrubbing may run in while `limit_run_time` is true."),
			"spaces": schema.ListAttribute{
				Description: "Storage spaces scrubbed on the schedule, in run order, by their `space_path` from `available_spaces`. " +
					"Spaces left out are not scrubbed on the schedule. Unset, DSM's order is kept as it is, spaces it can no longer " +
					"schedule included, and such a space does not block a change to the other settings. Set, an apply that finds the " +
					"order changed in DSM since the plan stops.",
				Optional:      true,
				Computed:      true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.List{kit.KeepUnset()},
			},
			"next_run": schema.StringAttribute{
				Description: "The next run DSM plans, as an RFC 3339 time; null when none is planned.",
				Computed:    true,
			},
			"available_spaces": schema.ListNestedAttribute{
				Description: "Storage spaces DSM can scrub on a schedule, sorted by path: the storage pools Storage Manager offers, " +
					"or, on a DSM without storage pools such as a virtual DSM, the volumes.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"space_path": schema.StringAttribute{Description: "DSM's path for the space, such as `/dev/vg1` or `/dev/sdb1`.", Computed: true},
						"volumes":    schema.ListAttribute{Description: "Volumes on the space, such as `/volume1`.", Computed: true, ElementType: types.StringType},
					},
				},
			},
		},
	}
}

func (r *storageScrubbingScheduleResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(scrubbingGroup)
}

func (r *storageScrubbingScheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *storageScrubbingScheduleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config scrubbingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.IntervalMonths; !v.IsNull() && !v.IsUnknown() {
		if _, ok := dsmstorage.IntervalFor(v.ValueInt64()); !ok {
			resp.Diagnostics.AddAttributeError(path.Root("interval_months"), "Invalid interval",
				fmt.Sprintf("DSM scrubs every 1, 3, 6 or 12 months; got %d.", v.ValueInt64()))
		}
	}

	if v := config.StartTime; !v.IsNull() && !v.IsUnknown() {
		if _, err := time.Parse(time.RFC3339, v.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("start_time"), "Invalid start time",
				"Set start_time to an RFC 3339 time, such as 2027-01-03T01:00:00Z.")
		}
	}

	validateWindow(ctx, path.Root("run_window"), config.RunWindow, &resp.Diagnostics)

	if emptyWindow(config.RunWindow) && !config.LimitRunTime.IsUnknown() && config.LimitRunTime.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("run_window"), "Empty run window",
			"With limit_run_time = true, scrubbing would never run: give run_window at least one hour.")
	}

	if v := config.Spaces; !v.IsNull() && !v.IsUnknown() {
		var spaces []types.String
		resp.Diagnostics.Append(v.ElementsAs(ctx, &spaces, false)...)

		seen := map[string]bool{}
		for _, s := range spaces {
			if !s.IsUnknown() && seen[s.ValueString()] {
				resp.Diagnostics.AddAttributeError(path.Root("spaces"), "Space listed twice", fmt.Sprintf("%q is listed twice.", s.ValueString()))
			}

			seen[s.ValueString()] = true
		}
	}
}

// ModifyPlan plans nothing when the configuration asks for what state has:
// a start_time naming the instant state has, in another offset, keeps state's
// text, since DSM keeps epoch seconds. When a write is due, every setting
// the configuration leaves unset is planned as unknown: DSM changes some
// itself (turning the schedule off clears interval_months, start_time and
// limit_run_time), and the apply's read-back shows what DSM has then.
func (r *storageScrubbingScheduleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var plan, state, config scrubbingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	if sameInstant(plan.StartTime, state.StartTime) {
		plan.StartTime = state.StartTime
	}

	if plan.Enabled.Equal(state.Enabled) && plan.IntervalMonths.Equal(state.IntervalMonths) && plan.StartTime.Equal(state.StartTime) &&
		plan.LimitRunTime.Equal(state.LimitRunTime) && plan.RunWindow.Equal(state.RunWindow) && plan.Spaces.Equal(state.Spaces) {
		resp.Diagnostics.Append(resp.Plan.Set(ctx, state)...)
		return
	}

	if config.Enabled.IsNull() {
		plan.Enabled = types.BoolUnknown()
	}

	if config.IntervalMonths.IsNull() {
		plan.IntervalMonths = types.Int64Unknown()
	}

	if config.StartTime.IsNull() {
		plan.StartTime = types.StringUnknown()
	}

	if config.LimitRunTime.IsNull() {
		plan.LimitRunTime = types.BoolUnknown()
	}

	if config.RunWindow.IsNull() {
		plan.RunWindow = types.MapUnknown(types.SetType{ElemType: types.Int64Type})
	}

	if config.Spaces.IsNull() {
		plan.Spaces = types.ListUnknown(types.StringType)
	}

	plan.NextRun = types.StringUnknown()
	plan.AvailableSpaces = types.ListUnknown(spaceType)

	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

// sameInstant reports whether two known RFC 3339 times name one instant.
func sameInstant(a, b types.String) bool {
	if a.IsNull() || a.IsUnknown() || b.IsNull() || b.IsUnknown() {
		return false
	}

	ta, errA := time.Parse(time.RFC3339, a.ValueString())
	tb, errB := time.Parse(time.RFC3339, b.ValueString())

	return errA == nil && errB == nil && ta.Equal(tb)
}

func (r *storageScrubbingScheduleResource) read(ctx context.Context) (scrubbing, error) {
	c := r.data.Client

	schedule, err := dsmstorage.GetScrubbing(ctx, c)
	if err != nil {
		return scrubbing{}, err
	}

	spaces, err := dsmstorage.ScrubbingSpaces(ctx, c)
	if err != nil {
		return scrubbing{}, err
	}

	return scrubbing{schedule: schedule, spaces: spaces}, nil
}

// epochValue is an epoch time as RFC 3339; prior is kept when it names the
// same instant, so a configured offset survives.
func epochValue(epoch int64, prior types.String) types.String {
	if epoch == 0 {
		return types.StringNull()
	}

	if !prior.IsNull() && !prior.IsUnknown() {
		if t, err := time.Parse(time.RFC3339, prior.ValueString()); err == nil && t.Unix() == epoch {
			return prior
		}
	}

	return types.StringValue(time.Unix(epoch, 0).UTC().Format(time.RFC3339))
}

// toModel turns what DSM has into state; prior gives the time strings to
// keep.
func (s scrubbing) toModel(prior scrubbingModel, diags *diag.Diagnostics) scrubbingModel {
	window, ds := weekValue(s.schedule.Plan)
	diags.Append(ds...)

	spaces, ds := types.ListValueFrom(context.Background(), types.StringType, s.schedule.Order)
	diags.Append(ds...)

	available := make([]attr.Value, 0, len(s.spaces))

	for _, sp := range s.spaces {
		vols, ds := types.ListValueFrom(context.Background(), types.StringType, sp.Volumes)
		diags.Append(ds...)

		obj, ds := types.ObjectValue(spaceType.AttrTypes, map[string]attr.Value{"space_path": types.StringValue(sp.Path), "volumes": vols})
		diags.Append(ds...)

		available = append(available, obj)
	}

	list, ds := types.ListValue(spaceType, available)
	diags.Append(ds...)

	interval := types.Int64Null()
	if months, ok := dsmstorage.Intervals[s.schedule.Interval]; ok {
		interval = types.Int64Value(months)
	}

	return scrubbingModel{
		ID:              types.StringValue(scrubbingGroup),
		Enabled:         types.BoolValue(s.schedule.Enabled),
		IntervalMonths:  interval,
		StartTime:       epochValue(s.schedule.StartTime, prior.StartTime),
		LimitRunTime:    types.BoolValue(s.schedule.Limited()),
		RunWindow:       window,
		Spaces:          spaces,
		NextRun:         epochValue(s.schedule.NextStartTime, types.StringNull()),
		AvailableSpaces: list,
	}
}

// wanted is the configuration resolved against what DSM has: every setting
// the configuration leaves unset keeps DSM's value.
type wanted struct {
	plan   dsmstorage.ScrubbingPlan
	spaces []string
	// spacesConfigured reports spaces the configuration sets; unset, DSM's
	// order is kept as it is, spaces it can no longer schedule included.
	spacesConfigured bool
	// heavy reports a change that restarts the schedule; light one that
	// keeps it.
	heavy, light, spacesChange bool
	// offProblem says why a schedule that ends up off cannot take the
	// configuration: DSM keeps no interval, start time, run-time limit or
	// new hours while it is off.
	offProblem string
}

func resolve(ctx context.Context, config scrubbingModel, current scrubbing, diags *diag.Diagnostics) wanted {
	s := current.schedule
	w := wanted{
		plan:   dsmstorage.ScrubbingPlan{StartTime: s.StartTime, Plan: s.Plan, Interval: s.Interval, Enabled: s.Enabled, RunTimeOption: s.RunTimeOption},
		spaces: s.Order,
	}

	if !config.Enabled.IsNull() {
		w.plan.Enabled = config.Enabled.ValueBool()
	}

	if !config.IntervalMonths.IsNull() {
		w.plan.Interval, _ = dsmstorage.IntervalFor(config.IntervalMonths.ValueInt64())
	}

	if !config.StartTime.IsNull() {
		if t, err := time.Parse(time.RFC3339, config.StartTime.ValueString()); err == nil {
			w.plan.StartTime = t.Unix()
		}
	}

	if !config.LimitRunTime.IsNull() {
		w.plan.RunTimeOption = dsmstorage.RunAllTime
		if config.LimitRunTime.ValueBool() {
			w.plan.RunTimeOption = dsmstorage.RunSettingTime
		}
	}

	if !config.RunWindow.IsNull() {
		week, ds := weekFrom(ctx, config.RunWindow)
		diags.Append(ds...)
		w.plan.Plan = week
	}

	if !config.Spaces.IsNull() {
		w.spaces, w.spacesConfigured = []string{}, true
		diags.Append(config.Spaces.ElementsAs(ctx, &w.spaces, false)...)
	}

	if !w.plan.Enabled {
		switch {
		case !config.IntervalMonths.IsNull():
			w.offProblem = "interval_months"
		case !config.StartTime.IsNull():
			w.offProblem = "start_time"
		case !config.LimitRunTime.IsNull() && config.LimitRunTime.ValueBool():
			w.offProblem = "limit_run_time"
		case w.plan.Plan != s.Plan:
			w.offProblem = "run_window"
		}

		// What DSM keeps while off: the hours it has, and nothing else.
		w.plan.Plan, w.plan.RunTimeOption = s.Plan, dsmstorage.RunAllTime
	}

	w.spacesChange = !slices.Equal(w.spaces, s.Order)
	w.heavy = w.spacesChange || w.plan.Enabled != s.Enabled || w.plan.Interval != s.Interval || w.plan.StartTime != s.StartTime
	w.light = w.plan.Plan != s.Plan || w.plan.RunTimeOption != s.RunTimeOption
	// Storage Manager restarts the schedule only when it stays on.
	w.plan.NewSchedule = w.heavy && w.plan.Enabled

	return w
}

// problem returns why DSM cannot take w, or nil. Spaces are checked only
// when the configuration sets them: DSM's own order may name a space it can
// no longer schedule, which Storage Manager leaves out of its form, and which
// must not block a change to the rest.
func (w wanted) problem(current scrubbing) error {
	for _, p := range w.spaces {
		if w.spacesConfigured && !slices.ContainsFunc(current.spaces, func(s dsmstorage.Space) bool { return s.Path == p }) {
			return kit.Problemf("DSM cannot scrub space %q on a schedule; available_spaces lists the ones it can", p)
		}
	}

	switch {
	case w.offProblem != "":
		return kit.Problemf("DSM keeps %s only while scheduled scrubbing is on: set enabled = true, or leave %s unset", w.offProblem, w.offProblem)
	case w.plan.Enabled && w.plan.Interval == 0:
		return kit.Problemf("DSM has no interval for the scrubbing schedule yet: set interval_months to turn it on")
	case w.plan.Enabled && w.plan.StartTime == 0:
		return kit.Problemf("DSM has no start time for the scrubbing schedule yet: set start_time to turn it on")
	case w.plan.RunTimeOption == dsmstorage.RunSettingTime && w.plan.Plan.Empty():
		return kit.Problemf("with limit_run_time = true, scrubbing would never run: give run_window at least one hour")
	}

	return nil
}

func (r *storageScrubbingScheduleResource) apply(ctx context.Context, config scrubbingModel, prior scrubbingModel, state *tfsdk.State,
	identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics,
) {
	c := r.data.Client

	var (
		want    wanted
		refused bool
	)

	got, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[scrubbing]{
		Kind:   "data scrubbing schedule",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, dsmstorage.Lock) },
		Read:   r.read,
		Write: func(ctx context.Context, current scrubbing) (bool, error) {
			want = resolve(ctx, config, current, diags)
			if diags.HasError() {
				return false, nil
			}

			if err := want.problem(current); err != nil {
				kit.AddError(diags, "Writing DSM data scrubbing schedule", err)
				refused = true

				return false, nil
			}

			// Configured spaces are authoritative: an order changed in DSM
			// after the plan would be overwritten unseen.
			if want.spacesConfigured && !prior.Spaces.IsNull() && !prior.Spaces.IsUnknown() {
				var before []string

				diags.Append(prior.Spaces.ElementsAs(ctx, &before, false)...)

				if !diags.HasError() && !slices.Equal(before, current.schedule.Order) {
					diags.AddError("Scrubbing spaces changed after the plan",
						"The spaces DSM scrubs on its schedule differ from the ones the plan was made against, so the apply stops instead of "+
							"overwriting changes nobody reviewed. Run terraform plan again.")

					refused = true

					return false, nil
				}
			}

			if !want.heavy && !want.light {
				return false, nil
			}

			// Storage Manager writes the spaces first, then the plan.
			if want.spacesChange {
				if err := dsmstorage.SetScrubbingSpaces(ctx, c, current.spaces, want.spaces); err != nil {
					return true, err
				}
			}

			return true, dsmstorage.SetScrubbingPlan(ctx, c, want.plan)
		},
		Shows: func(s scrubbing) bool {
			got := s.schedule
			p := want.plan

			// Off, DSM clears the interval, start time and run-time option.
			if !p.Enabled {
				return !got.Enabled && slices.Equal(got.Order, want.spaces)
			}

			return got.Enabled == p.Enabled && got.Interval == p.Interval && got.StartTime == p.StartTime && got.Plan == p.Plan &&
				got.RunTimeOption == p.RunTimeOption && slices.Equal(got.Order, want.spaces)
		},
	})
	// After an error, state stays as it was (nothing, on create): DSM's read
	// would contradict the plan, and Terraform would bury the error under
	// inconsistent-result reports. The next refresh shows what DSM has.
	if !ok || refused || diags.HasError() {
		return
	}

	if prior.StartTime.IsNull() || prior.StartTime.IsUnknown() {
		prior.StartTime = config.StartTime
	}

	diags.Append(state.Set(ctx, got.toModel(prior, diags))...)
	kit.SetSettingsIdentity(ctx, identity, scrubbingGroup, diags)
}

func (r *storageScrubbingScheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config scrubbingModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, scrubbingModel{StartTime: config.StartTime}, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *storageScrubbingScheduleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior scrubbingModel

	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	got, err := r.read(ctx)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM data scrubbing schedule", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, got.toModel(prior, &resp.Diagnostics))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, scrubbingGroup, &resp.Diagnostics)
}

func (r *storageScrubbingScheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config, prior, plan scrubbingModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The planned text of the start time is kept while DSM shows its instant.
	if !plan.StartTime.IsNull() && !plan.StartTime.IsUnknown() {
		prior.StartTime = plan.StartTime
	}

	r.apply(ctx, config, prior, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *storageScrubbingScheduleResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *storageScrubbingScheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, scrubbingGroup, req, resp)
}

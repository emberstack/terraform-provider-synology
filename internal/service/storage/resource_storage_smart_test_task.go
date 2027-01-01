package storage

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const smartTestKind = "test task"

// smartTestCreateLock is the dsm.Serialize key held from the list before a
// create to the read that names the new task. DSM's answer to a create names
// none, so the task is the one of its name that was not listed before, and
// Terraform creates resources in parallel.
const smartTestCreateLock = "smart-test-create"

// smartTestTypes maps the tests of the type attribute to DSM's test_style.
var smartTestTypes = map[string]string{"quick": dsmstorage.SmartTestStyleQuick, "extended": dsmstorage.SmartTestStyleExtended}

var (
	_ resource.ResourceWithConfigure      = (*storageSmartTestTaskResource)(nil)
	_ resource.ResourceWithImportState    = (*storageSmartTestTaskResource)(nil)
	_ resource.ResourceWithIdentity       = (*storageSmartTestTaskResource)(nil)
	_ resource.ResourceWithValidateConfig = (*storageSmartTestTaskResource)(nil)
)

// NewStorageSmartTestTaskResource returns the synology_storage_smart_test_task
// resource.
func NewStorageSmartTestTaskResource() resource.Resource {
	return &storageSmartTestTaskResource{}
}

type storageSmartTestTaskResource struct {
	data *kit.ProviderData
}

type storageSmartTestTaskResourceModel struct {
	ID       types.Int64  `tfsdk:"id"`
	Name     types.String `tfsdk:"name"`
	Enabled  types.Bool   `tfsdk:"enabled"`
	Type     types.String `tfsdk:"type"`
	Schedule types.Object `tfsdk:"schedule"`
}

type storageSmartTestTaskIdentityModel struct {
	ID types.Int64 `tfsdk:"id"`
}

// smartTestScheduleModel is the schedule block.
type smartTestScheduleModel struct {
	Frequency        types.String `tfsdk:"frequency"`
	DaysOfWeek       types.Set    `tfsdk:"days_of_week"`
	Date             types.String `tfsdk:"date"`
	DateRepeat       types.String `tfsdk:"date_repeat"`
	Hour             types.Int64  `tfsdk:"hour"`
	Minute           types.Int64  `tfsdk:"minute"`
	RepeatEveryHours types.Int64  `tfsdk:"repeat_every_hours"`
	RepeatUntilHour  types.Int64  `tfsdk:"repeat_until_hour"`
}

var smartTestScheduleAttrTypes = map[string]attr.Type{
	"frequency":          types.StringType,
	"days_of_week":       types.SetType{ElemType: types.StringType},
	"date":               types.StringType,
	"date_repeat":        types.StringType,
	"hour":               types.Int64Type,
	"minute":             types.Int64Type,
	"repeat_every_hours": types.Int64Type,
	"repeat_until_hour":  types.Int64Type,
}

func (r *storageSmartTestTaskResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_smart_test_task"
}

func (r *storageSmartTestTaskResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A scheduled S.M.A.R.T. test of every drive that supports it (Storage Manager > HDD/SSD > Settings > Test " +
			"Scheduler). The task is bound to DSM's id: a task deleted in DSM is created again. Test tasks share their ids with " +
			"Task Scheduler's tasks, and DSM gives a new task the id of a deleted one, so a test task under the id with another " +
			"name, a task renamed in DSM included, is refused as replaced outside Terraform and never changed or deleted: a task " +
			"renamed in DSM must be renamed back. After a rename by Terraform that DSM did not confirm, the next refresh takes the " +
			"name DSM shows. A task that tests selected drives, and an IronWolf Health test, are not managed: importing one is " +
			"refused. Destroying deletes the task; it holds no data.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "DSM's id of the task, which binds the resource to it.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Task name, unique among test tasks. Renamed in place. A name another test task already has is refused: " +
					"to manage that task, import it.",
				Required: true,
			},
			"enabled": schema.BoolAttribute{
				Description: "Whether the task runs on its schedule. Defaults to `true`.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"type": schema.StringAttribute{
				Description: "The test: `quick` or `extended`.",
				Required:    true,
				Validators:  []validator.String{kit.OneOf{"quick", "extended"}},
			},
			"schedule": smartTestScheduleAttribute(),
		},
	}
}

func smartTestScheduleAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Description: "When the task runs, as the Schedule tab of Storage Manager's form sets it. DSM's own clock and time zone apply.",
		Required:    true,
		Attributes: map[string]schema.Attribute{
			"frequency": schema.StringAttribute{
				Description: "`weekly`, on `days_of_week`; or `date`: on `date`, repeated by `date_repeat`.",
				Required:    true,
			},
			"days_of_week": schema.SetAttribute{
				Description: "Days the task runs: `sunday` to `saturday`; all seven run it daily. Required with `weekly`, not allowed " +
					"otherwise; never empty.",
				Optional:    true,
				ElementType: types.StringType,
			},
			"date": schema.StringAttribute{
				Description: "Date of the first run, such as `2027-01-31`. Required with `date`, not allowed otherwise.",
				Optional:    true,
			},
			"date_repeat": schema.StringAttribute{
				Description: "How a `date` schedule repeats: `none`, `monthly`, `every_3_months`, `every_6_months` or `yearly`. " +
					"Defaults to `none`, the only value with `weekly`.",
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("none"),
			},
			"hour": schema.Int64Attribute{
				Description: "Hour of the first run on each day, 0 to 23.",
				Required:    true,
			},
			"minute": schema.Int64Attribute{
				Description: "Minute of the run, 0 to 59. Defaults to 0.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
			},
			"repeat_every_hours": schema.Int64Attribute{
				Description: "Run again every this many hours from `hour` until `repeat_until_hour`, 1 to 23. Defaults to 0, no repeat.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
			},
			"repeat_until_hour": schema.Int64Attribute{
				Description: "Last hour a repeat runs in, 0 to 23 and not before `hour`. Storage Manager's form offers the repeat hours " +
					"only: `hour` plus a multiple of `repeat_every_hours`. Required with a repeat, not allowed without.",
				Optional: true,
			},
		},
	}
}

func (r *storageSmartTestTaskResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.Int64Attribute{
				Description:       "DSM's id of the task.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *storageSmartTestTaskResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *storageSmartTestTaskResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config storageSmartTestTaskResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(checkSmartTestSchedule(ctx, config.Schedule)...)

	if kit.Known(config.Name) && strings.TrimSpace(config.Name.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Invalid task name", "A task name must not be empty.")
	}
}

// smartTestScheduleFrom reads a schedule block. Unset attributes take their
// defaults, as in a configuration, which has no defaults applied. It reports
// false while any part is unknown.
func smartTestScheduleFrom(ctx context.Context, v types.Object) (dsmstorage.SmartTestSchedule, bool, diag.Diagnostics) {
	var s dsmstorage.SmartTestSchedule

	if !kit.Known(v) {
		return s, false, nil
	}

	var m smartTestScheduleModel

	diags := v.As(ctx, &m, basetypes.ObjectAsOptions{})
	if diags.HasError() {
		return s, false, diags
	}

	known := !m.Frequency.IsUnknown() && !m.Date.IsUnknown() && !m.DateRepeat.IsUnknown() && !m.DaysOfWeek.IsUnknown() &&
		!m.Hour.IsUnknown() && !m.Minute.IsUnknown() && !m.RepeatEveryHours.IsUnknown() && !m.RepeatUntilHour.IsUnknown()

	var days []string

	for _, e := range m.DaysOfWeek.Elements() {
		day, ok := e.(types.String)
		if !ok || day.IsUnknown() {
			known = false
			continue
		}

		days = append(days, day.ValueString())
	}

	s = dsmstorage.SmartTestSchedule{
		Frequency:       m.Frequency.ValueString(),
		DaysOfWeek:      days,
		Date:            m.Date.ValueString(),
		DateRepeat:      "none",
		Hour:            m.Hour.ValueInt64(),
		Minute:          m.Minute.ValueInt64(),
		RepeatHours:     m.RepeatEveryHours.ValueInt64(),
		RepeatUntilHour: m.RepeatUntilHour.ValueInt64(),
	}

	if kit.Known(m.DateRepeat) {
		s.DateRepeat = m.DateRepeat.ValueString()
	}

	// Without a repeat, the until hour is the first hour; with one it is
	// required.
	at := path.Root("schedule").AtName("repeat_until_hour")

	switch {
	case s.RepeatHours != 0 && m.RepeatUntilHour.IsNull():
		diags.AddAttributeError(at, "Missing repeat_until_hour", "Set repeat_until_hour together with repeat_every_hours.")
	case s.RepeatHours == 0 && kit.Known(m.RepeatUntilHour):
		diags.AddAttributeError(at, "repeat_until_hour without a repeat", "repeat_until_hour applies with repeat_every_hours only.")
	case s.RepeatHours == 0:
		s.RepeatUntilHour = 0
	}

	return s, known, diags
}

// checkSmartTestSchedule reports every problem of a configured schedule. An
// empty set or date is refused: DSM keeps no empty value, so it would read
// back as null.
func checkSmartTestSchedule(ctx context.Context, v types.Object) diag.Diagnostics {
	var diags diag.Diagnostics

	if !kit.Known(v) {
		return diags
	}

	var m smartTestScheduleModel
	if diags.Append(v.As(ctx, &m, basetypes.ObjectAsOptions{})...); diags.HasError() {
		return diags
	}

	at := path.Root("schedule")

	if kit.Known(m.DaysOfWeek) && len(m.DaysOfWeek.Elements()) == 0 {
		diags.AddAttributeError(at.AtName("days_of_week"), "Invalid schedule", "days_of_week must not be empty: list a day, or leave it unset.")
	}

	if kit.Known(m.Date) && m.Date.ValueString() == "" {
		diags.AddAttributeError(at.AtName("date"), "Invalid schedule", "date must not be empty: set a date, or leave it unset.")
	}

	s, known, d := smartTestScheduleFrom(ctx, v)
	if diags.Append(d...); !known || diags.HasError() {
		return diags
	}

	for _, p := range s.Validate() {
		diags.AddAttributeError(at.AtName(p.Attribute), "Invalid schedule", p.Attribute+" "+p.Message+".")
	}

	return diags
}

// smartTestScheduleValue is the state of a schedule DSM holds.
func smartTestScheduleValue(s dsmstorage.SmartTestSchedule) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics

	days := types.SetNull(types.StringType)

	if len(s.DaysOfWeek) > 0 {
		elems := make([]attr.Value, 0, len(s.DaysOfWeek))
		for _, d := range s.DaysOfWeek {
			elems = append(elems, types.StringValue(d))
		}

		set, d := types.SetValue(types.StringType, elems)
		diags.Append(d...)

		days = set
	}

	date := types.StringNull()
	if s.Frequency == dsmstorage.SmartTestDate {
		date = types.StringValue(s.Date)
	}

	until := types.Int64Null()
	if s.RepeatHours != 0 {
		until = types.Int64Value(s.RepeatUntilHour)
	}

	obj, d := types.ObjectValue(smartTestScheduleAttrTypes, map[string]attr.Value{
		"frequency":          types.StringValue(s.Frequency),
		"days_of_week":       days,
		"date":               date,
		"date_repeat":        types.StringValue(s.DateRepeat),
		"hour":               types.Int64Value(s.Hour),
		"minute":             types.Int64Value(s.Minute),
		"repeat_every_hours": types.Int64Value(s.RepeatHours),
		"repeat_until_hour":  until,
	})
	diags.Append(d...)

	return obj, diags
}

// smartTestSpec builds what a write sends from the plan.
func smartTestSpec(ctx context.Context, plan storageSmartTestTaskResourceModel) (dsmstorage.SmartTestSpec, diag.Diagnostics) {
	schedule, _, diags := smartTestScheduleFrom(ctx, plan.Schedule)

	return dsmstorage.SmartTestSpec{
		Name:     plan.Name.ValueString(),
		Enabled:  plan.Enabled.ValueBool(),
		Style:    smartTestTypes[plan.Type.ValueString()],
		Schedule: schedule,
	}, diags
}

// smartTestMatches reports whether DSM's task is what spec wrote.
func smartTestMatches(got dsmstorage.SmartTest, spec dsmstorage.SmartTestSpec) bool {
	return got.Name == spec.Name && got.Enabled == spec.Enabled && got.Style == spec.Style && smartTestUnmanaged(got) == "" &&
		got.Schedule != nil && got.Schedule.Equal(spec.Schedule)
}

// smartTestUnmanaged says why DSM's task is not one the resource manages, or
// returns "".
func smartTestUnmanaged(t dsmstorage.SmartTest) string {
	switch {
	case t.TestType != dsmstorage.SmartTestTypeSmart:
		return fmt.Sprintf("DSM's test task with id %d, %q, is of test type %q: an IronWolf Health test, alone or with a S.M.A.R.T. "+
			"test. This resource manages S.M.A.R.T. tests only.", t.ID, t.Name, t.TestType)
	case t.Range != dsmstorage.SmartTestRangeAll:
		return fmt.Sprintf("DSM's test task with id %d, %q, tests selected drives. This resource manages tests of every supported "+
			"drive only.", t.ID, t.Name)
	case t.Style != dsmstorage.SmartTestStyleQuick && t.Style != dsmstorage.SmartTestStyleExtended:
		return fmt.Sprintf("DSM's test task with id %d, %q, runs a test of style %q, which is neither quick nor extended.", t.ID, t.Name, t.Style)
	}

	return ""
}

// observedSmartTest is a test task read from DSM: its list entry and get.
type observedSmartTest struct {
	listed dsmstorage.SmartTestListed
	task   dsmstorage.SmartTest
}

// readSmartTest finds the task id and reads it. It returns false when the
// complete list does not hold it.
func readSmartTest(ctx context.Context, c *client.Client, id int64) (observedSmartTest, bool, error) {
	l, found, err := dsmstorage.FindSmartTest(ctx, c, id)
	if err != nil || !found {
		return observedSmartTest{}, found, err
	}

	t, err := dsmstorage.GetSmartTest(ctx, c, id)
	if err != nil {
		return observedSmartTest{}, false, err
	}

	return observedSmartTest{listed: l, task: t}, true, nil
}

// createdSmartTest returns the task a create of name made: the one of the
// name that is not among before, the tasks listed ahead of the create. DSM
// keeps the names of test tasks unique, so there is at most one.
func createdSmartTest(ctx context.Context, c *client.Client, before []dsmstorage.SmartTestListed, name string) (observedSmartTest, bool, error) {
	named, err := dsmstorage.SmartTestsNamed(ctx, c, name)
	if err != nil {
		return observedSmartTest{}, false, err
	}

	for _, t := range named {
		known := false

		for _, b := range before {
			known = known || b.ID == t.ID
		}

		if !known {
			return readSmartTest(ctx, c, t.ID)
		}
	}

	return observedSmartTest{}, false, nil
}

func (r *storageSmartTestTaskResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan storageSmartTestTaskResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	spec, diags := smartTestSpec(ctx, plan)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	defer dsm.Serialize(c, smartTestCreateLock)()

	before, err := dsmstorage.SmartTests(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM test tasks before create", err)
		return
	}

	for _, t := range before {
		if t.Name == spec.Name {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Test task already exists",
				fmt.Sprintf("DSM already has a test task named %q (id %d). The provider never adopts an existing task; import it with "+
					"an import block (id = %q) instead.", spec.Name, t.ID, strconv.FormatInt(t.ID, 10)))

			return
		}
	}

	if err := dsmstorage.CreateSmartTest(ctx, c, spec); err != nil {
		kit.AddError(&resp.Diagnostics, "Creating DSM test task", err)

		// The outcome is unknown: read instead of sending the create again.
		if client.OutcomeUnknown(err) {
			r.lostCreate(ctx, before, spec, resp)
		}

		return
	}

	var created *observedSmartTest

	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		o, found, err := createdSmartTest(ctx, c, before, spec.Name)
		if found {
			created = &o
		}

		return found && smartTestMatches(o.task, spec), err
	})

	switch {
	case err != nil && created == nil:
		kit.CreatedUnread(&resp.Diagnostics, smartTestKind, spec.Name, err)
		return
	case err != nil:
		// A read showed the task before reading failed: it is saved as
		// tainted, with the error.
		kit.AddError(&resp.Diagnostics, "Reading DSM test task after create", err)
	case created == nil:
		resp.Diagnostics.AddError("DSM accepted the create, but the task did not appear",
			fmt.Sprintf("DSM answered the create of the test task %q, but does not list it. Check Storage Manager > HDD/SSD > "+
				"Settings > Test Scheduler.", spec.Name))

		return
	}

	if !r.setState(ctx, &resp.State, resp.Identity, *created, &resp.Diagnostics) {
		resp.Diagnostics.AddError("DSM test task created, but not saved to state",
			fmt.Sprintf("DSM created the test task %q with id %d, but it could not be saved to state. Import it with an import block "+
				"(id = %q), or delete it in DSM.", spec.Name, created.task.ID, strconv.FormatInt(created.task.ID, 10)))

		return
	}

	if !converged && err == nil {
		kit.NotStored(&resp.Diagnostics, smartTestKind, "name, type, switch or schedule", false)
	}
}

// lostCreate resolves a create whose outcome is unknown: a task of the name
// that was not listed before and is exactly what spec wrote is saved, tainted.
// Anything else leaves nothing in state.
func (r *storageSmartTestTaskResource) lostCreate(ctx context.Context, before []dsmstorage.SmartTestListed, spec dsmstorage.SmartTestSpec,
	resp *resource.CreateResponse,
) {
	o, found, err := createdSmartTest(ctx, r.data.Client, before, spec.Name)
	if err == nil && found && smartTestMatches(o.task, spec) {
		if r.setState(ctx, &resp.State, resp.Identity, o, &resp.Diagnostics) {
			kit.LostReply(&resp.Diagnostics, smartTestKind, spec.Name, false)
		}

		return
	}

	resp.Diagnostics.AddError("DSM test task may have been created",
		fmt.Sprintf("DSM did not confirm the create of the test task %q, and the provider could not tell whether it made one as "+
			"configured, so nothing is in state. Check Storage Manager > HDD/SSD > Settings > Test Scheduler for a task this "+
			"create made, and delete or import it: the next apply refuses the name while a task has it.", spec.Name))
}

func (r *storageSmartTestTaskResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state storageSmartTestTaskResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	o, found, err := readSmartTest(ctx, r.data.Client, state.ID.ValueInt64())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM test task", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, storageSmartTestTaskIdentityModel{ID: state.ID})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if detail := smartTestReplaced(state, o.listed, markers.RenamePending); detail != "" {
		resp.Diagnostics.AddError("Test task was replaced outside Terraform", detail)
		return
	}

	if detail := smartTestUnmanaged(o.task); detail != "" {
		resp.Diagnostics.AddError("Test task is not one this resource manages", detail)
		return
	}

	if r.setState(ctx, &resp.State, resp.Identity, o, &resp.Diagnostics) && markers.RenamePending {
		resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, kit.Markers{})...)
	}
}

func (r *storageSmartTestTaskResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state storageSmartTestTaskResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	c := r.data.Client
	id := state.ID.ValueInt64()

	current, found, err := readSmartTest(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM test task before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Test task was deleted outside Terraform",
			fmt.Sprintf("DSM has no test task with id %d any more. Refresh, and Terraform plans to create it again.", id))

		return
	}

	if detail := smartTestReplaced(state, current.listed, false); detail != "" {
		resp.Diagnostics.AddError("Test task was replaced outside Terraform", detail+smartTestRenameHint(markers))
		return
	}

	spec, diags := smartTestSpec(ctx, plan)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	// DSM refuses a name another test task has with its code for a busy
	// system, which would leave the rename pending: refuse it from the list.
	if spec.Name != current.task.Name {
		taken, err := dsmstorage.SmartTestsNamed(ctx, c, spec.Name)
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM test tasks before update", err)
			return
		}

		if len(taken) > 0 {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Test task name is taken",
				fmt.Sprintf("DSM already has a test task named %q (id %d), and keeps the names of test tasks unique.", spec.Name, taken[0].ID))

			return
		}
	}

	var updated *observedSmartTest

	writeErr := dsmstorage.SetSmartTest(ctx, c, current.task, spec)

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM test task",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			o, found, err := readSmartTest(ctx, c, id)
			if found {
				updated = &o
			}

			return found && smartTestMatches(o.task, spec), err
		},
		NotStored: "The task reads back differently from the configuration.",
	})

	saved := state.Name.ValueString()

	if updated != nil && r.setState(ctx, &resp.State, resp.Identity, *updated, &resp.Diagnostics) {
		saved = updated.task.Name
	}

	// A rename DSM may still apply leaves the next read to take the name DSM
	// shows under the id.
	markers.RenamePending = spec.Name != saved && (markers.RenamePending || writeErr == nil || client.OutcomeUnknown(writeErr))
	resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, markers)...)
}

func (r *storageSmartTestTaskResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state storageSmartTestTaskResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	c := r.data.Client
	id := state.ID.ValueInt64()

	current, found, err := dsmstorage.FindSmartTest(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM test task before delete", err)
		return
	}

	if !found {
		return
	}

	if detail := smartTestReplaced(state, current, false); detail != "" {
		resp.Diagnostics.AddError("Test task was replaced outside Terraform", detail+smartTestRenameHint(markers))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM test task",
		Err:     dsmstorage.DeleteSmartTest(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmstorage.FindSmartTest(ctx, c, id)
			return !found, err
		},
		NotStored: fmt.Sprintf("The test task with id %d is still listed.", id),
	})
}

func (r *storageSmartTestTaskResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		var identity storageSmartTestTaskIdentityModel
		if resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...); resp.Diagnostics.HasError() {
			return
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identity.ID)...)

		return
	}

	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 0 {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("The import ID of a test task is DSM's id of the task, a number such as 3, not %q. The ids are listed by the "+
				"synology_tasks data source.", req.ID))

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// smartTestReplaced explains why DSM's test task with the id in state is not
// the one Terraform manages, or returns "". Test tasks share their ids with
// Task Scheduler's tasks, and DSM gives a new task the id of a deleted one,
// so a task of another name under the id is taken for another task: one
// renamed in DSM is refused too, rather than risk changing a stranger's task.
// A name that is unknown, as after an import, binds to whatever DSM holds,
// and so does any name when bind is set: only Read sets it, after a rename by
// Terraform DSM never confirmed. Update and Delete never bind, so a plan made
// without a refresh cannot write to or delete another task under the id.
func smartTestReplaced(state storageSmartTestTaskResourceModel, l dsmstorage.SmartTestListed, bind bool) string {
	if bind || !kit.Known(state.Name) || l.Name == state.Name.ValueString() {
		return ""
	}

	return fmt.Sprintf("DSM's test task with id %d is named %q, but state has %q. DSM gives a new task the id of a deleted one, so the "+
		"provider cannot tell a task renamed in DSM from another task, and will not change or delete it. Rename it back in DSM if it "+
		"is the task Terraform manages; otherwise forget the old one with a removed block (lifecycle { destroy = false }) and import "+
		"or create the task again.", state.ID.ValueInt64(), l.Name, state.Name.ValueString())
}

// smartTestRenameHint points to a refresh when a rename by Terraform was never
// confirmed: only a refresh takes the name DSM shows under the id.
func smartTestRenameHint(m kit.Markers) string {
	if !m.RenamePending {
		return ""
	}

	return " An earlier rename of this task by Terraform was never confirmed. If DSM's task under the id is that task, refresh " +
		"(plan without -refresh=false), which takes the name DSM shows."
}

// setState writes an observed task to state and identity, and reports
// whether it did. Only its own errors stop it: the caller's diagnostics may
// already hold the error of a write DSM applied, and state must follow DSM all
// the same.
func (r *storageSmartTestTaskResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, o observedSmartTest,
	diags *diag.Diagnostics,
) bool {
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	t := o.task

	if detail := smartTestUnmanaged(t); detail != "" {
		own.AddError("Test task is not one this resource manages", detail)
		return false
	}

	if t.Schedule == nil {
		kit.AddError(&own, "Reading DSM test task", t.ScheduleErr)
		return false
	}

	schedule, d := smartTestScheduleValue(*t.Schedule)
	if own.Append(d...); own.HasError() {
		return false
	}

	kind := "quick"
	if t.Style == dsmstorage.SmartTestStyleExtended {
		kind = "extended"
	}

	own.Append(state.Set(ctx, storageSmartTestTaskResourceModel{
		ID:       types.Int64Value(t.ID),
		Name:     types.StringValue(t.Name),
		Enabled:  types.BoolValue(t.Enabled),
		Type:     types.StringValue(kind),
		Schedule: schedule,
	})...)

	if identity != nil {
		own.Append(identity.Set(ctx, storageSmartTestTaskIdentityModel{ID: types.Int64Value(t.ID)})...)
	}

	return !own.HasError()
}

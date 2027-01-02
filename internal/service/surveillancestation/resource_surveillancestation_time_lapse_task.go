package surveillancestation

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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsurveillancestation "github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const timeLapseKind = "time lapse task"

// timeLapseLock is the dsm.Serialize key every time lapse write holds, from
// the list before it to the read that confirms it. Surveillance Station's
// answer to a create names no task, so the task is the one of its name that
// was not listed before, and Terraform writes resources in parallel.
const timeLapseLock = "surveillancestation-time-lapse"

var (
	_ resource.ResourceWithConfigure      = (*surveillanceStationTimeLapseTaskResource)(nil)
	_ resource.ResourceWithImportState    = (*surveillanceStationTimeLapseTaskResource)(nil)
	_ resource.ResourceWithIdentity       = (*surveillanceStationTimeLapseTaskResource)(nil)
	_ resource.ResourceWithValidateConfig = (*surveillanceStationTimeLapseTaskResource)(nil)
)

// NewSurveillanceStationTimeLapseTaskResource returns the
// synology_surveillancestation_time_lapse_task resource.
func NewSurveillanceStationTimeLapseTaskResource() resource.Resource {
	return &surveillanceStationTimeLapseTaskResource{}
}

type surveillanceStationTimeLapseTaskResource struct {
	data *kit.ProviderData
}

type surveillanceStationTimeLapseTaskResourceModel struct {
	ID                      types.Int64  `tfsdk:"id"`
	Name                    types.String `tfsdk:"name"`
	CameraID                types.Int64  `tfsdk:"camera_id"`
	Enabled                 types.Bool   `tfsdk:"enabled"`
	CompressionRate         types.Int64  `tfsdk:"compression_rate"`
	FrameRate               types.String `tfsdk:"frame_rate"`
	FileMinutes             types.Int64  `tfsdk:"file_minutes"`
	EventRate               types.Int64  `tfsdk:"event_rate"`
	Events                  types.Set    `tfsdk:"events"`
	KeepDays                types.Int64  `tfsdk:"keep_days"`
	KeepSizeGB              types.Int64  `tfsdk:"keep_size_gb"`
	ScheduleMode            types.String `tfsdk:"schedule_mode"`
	KeepRecordingsOnDestroy types.Bool   `tfsdk:"keep_recordings_on_destroy"`
}

// What schedule_mode reads: scheduleAllWeek for a task that runs every half hour
// of the week, the only schedule the provider writes, and schedulePartWeek
// for one that leaves some out. No configuration can name the second, so it
// is a change the next apply puts back.
const (
	scheduleAllWeek  = "all_week"
	schedulePartWeek = "part_week"
)

type surveillanceStationTimeLapseTaskIdentityModel struct {
	ID types.Int64 `tfsdk:"id"`
}

func (r *surveillanceStationTimeLapseTaskResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_surveillancestation_time_lapse_task"
}

func (r *surveillanceStationTimeLapseTaskResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A time lapse task of Surveillance Station (Time Lapse): it condenses a camera's recordings into short videos, " +
			"all week. The task is bound to Surveillance Station's id: one deleted there is created again. Surveillance Station " +
			"cannot create a task without a limit by days, so a task with `keep_days` 0 is created with one and changed at once. A " +
			"task that makes one video of a time range is not managed: importing one is refused, and so is reading a managed " +
			"task changed into one. Importing a task that runs only part of the week is refused too; a managed task changed to " +
			"run only part of the week is put back to all week by the next apply (see `schedule_mode`). " +
			"Not managed either: the stream the videos are made from and the folder they are stored in. Deleting a camera " +
			"deletes none of its tasks. Destroying deletes the task with its videos, unless `keep_recordings_on_destroy` is set.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Surveillance Station's id of the task, which binds the resource to it.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Task name, unique among time lapse tasks, those deleted with their videos kept included. Renamed in " +
					"place. A name another task already has is refused: to manage that task, import it.",
				Required:   true,
				Validators: []validator.String{kit.NotEmpty{}},
			},
			"camera_id": schema.Int64Attribute{
				Description: "Surveillance Station's id of the camera whose recordings the task condenses, such as the `id` of a " +
					"`synology_surveillancestation_camera`. Surveillance Station cannot change the camera of a task: changing it " +
					"replaces the task.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"enabled": schema.BoolAttribute{
				Description: "Whether the task runs. Defaults to `true`.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"compression_rate": schema.Int64Attribute{
				Description: "How many times faster than recorded the video plays, such as 240, which turns four hours into a " +
					"minute. Surveillance Station's form offers 60 to 100000.",
				Required: true,
			},
			"frame_rate": schema.StringAttribute{
				Description: "How many frames the video keeps: `low`, `medium`, `high` or `best`, or `per_second`, one frame of " +
					"every second recorded. Defaults to `high`.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString("high"),
				Validators: []validator.String{kit.OneOf(dsmsurveillancestation.TimeLapseFrameRateNames)},
			},
			"file_minutes": schema.Int64Attribute{
				Description: "Length of one video, in minutes. Surveillance Station's form offers 1 to 240. Defaults to 6.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(6),
			},
			"event_rate": schema.Int64Attribute{
				Description: "Rate the video plays at while one of `events` lasts: 1 for the speed it was recorded at, or a " +
					"compression rate of its own, below `compression_rate`. Left unset, events do not change the speed.",
				Optional: true,
			},
			"events": schema.SetAttribute{
				Description: "Events the video slows down for, at `event_rate`. Each is one of `" +
					strings.Join(dsmsurveillancestation.TimeLapseEventNames, "`, `") + "`; the `application_` events are those of " +
					"the camera's own applications, in the order the camera lists them. Defaults to none.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Default:     setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			},
			"keep_days": schema.Int64Attribute{
				Description: "Days videos are kept; older ones are deleted. 0 turns the limit off. Defaults to 180.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(180),
			},
			"keep_size_gb": schema.Int64Attribute{
				Description: "Size the videos may take, in GB; the oldest are deleted beyond it. 0 turns the limit off. Defaults to 0.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
			},
			"schedule_mode": schema.StringAttribute{
				Description: "When the task runs: `all_week`, the only value that can be set, and the default. For a task changed " +
					"in Surveillance Station to run only part of the week, state reads `part_week`, so the next apply makes it run " +
					"all week again. To keep such a schedule, ignore changes of `schedule_mode` " +
					"(`lifecycle { ignore_changes = [schedule_mode] }`): it is then left as it is.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString(scheduleAllWeek),
				Validators: []validator.String{kit.OneOf{scheduleAllWeek}},
			},
			"keep_recordings_on_destroy": schema.BoolAttribute{
				Description: "Whether destroying keeps the videos. Surveillance Station then keeps the task as a deleted task that " +
					"holds them, and its name: a new task cannot take the name until that one is deleted in Surveillance Station. " +
					"Defaults to false: destroying deletes the videos.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
		},
	}
}

func (r *surveillanceStationTimeLapseTaskResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest,
	resp *resource.IdentitySchemaResponse,
) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.Int64Attribute{
				Description:       "Surveillance Station's id of the task.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *surveillanceStationTimeLapseTaskResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *surveillanceStationTimeLapseTaskResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest,
	resp *resource.ValidateConfigResponse,
) {
	var config surveillanceStationTimeLapseTaskResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if kit.Known(config.Events) {
		if _, err := dsmsurveillancestation.TimeLapseEventIDs(kit.SetStrings(ctx, config.Events, &resp.Diagnostics)); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("events"), "Invalid event",
				err.Error()+": use "+strings.Join(dsmsurveillancestation.TimeLapseEventNames, ", ")+".")
		}
	}
}

// timeLapseSpec builds what a write sends from the plan. A plan holds
// schedulePartWeek only when the configuration ignores changes of
// schedule_mode, which keeps what state read: the schedule is then left as
// the task has it.
func timeLapseSpec(ctx context.Context, plan surveillanceStationTimeLapseTaskResourceModel) (dsmsurveillancestation.TimeLapseSpec, diag.Diagnostics) {
	var diags diag.Diagnostics

	events, err := dsmsurveillancestation.TimeLapseEventIDs(kit.SetStrings(ctx, plan.Events, &diags))
	if err != nil {
		diags.AddAttributeError(path.Root("events"), "Invalid event", err.Error())
	}

	return dsmsurveillancestation.TimeLapseSpec{
		Name:            plan.Name.ValueString(),
		CameraID:        plan.CameraID.ValueInt64(),
		Enabled:         plan.Enabled.ValueBool(),
		CompressionRate: plan.CompressionRate.ValueInt64(),
		FrameRate:       dsmsurveillancestation.TimeLapseFrameRates[plan.FrameRate.ValueString()],
		FileMinutes:     plan.FileMinutes.ValueInt64(),
		EventRate:       kit.Int64Ptr(plan.EventRate),
		Events:          events,
		KeepDays:        plan.KeepDays.ValueInt64(),
		KeepSizeGB:      plan.KeepSizeGB.ValueInt64(),
		KeepSchedule:    plan.ScheduleMode.ValueString() == schedulePartWeek,
	}, diags
}

// timeLapseUnmanaged says why Surveillance Station's task is not one the
// resource manages, or returns "". A task that runs only part of the week
// counts only while it is being imported: the apply after the import would
// replace a schedule someone made by hand. On a managed task it is drift,
// which state shows and the next apply puts back.
func timeLapseUnmanaged(t dsmsurveillancestation.TimeLapse, importing bool) string {
	_, rate := nameOf(t.FrameRate, dsmsurveillancestation.TimeLapseFrameRates)
	_, events := dsmsurveillancestation.TimeLapseEventsOf(t.Events)

	var what string

	switch {
	case !t.Scheduled:
		what = "makes one video of a time range"
	case !t.AllWeek && importing:
		what = "runs only part of the week"
	case !rate:
		what = fmt.Sprintf("holds the frame rate %d, which the provider has no name for", t.FrameRate)
	case !t.EventRateKnown:
		what = "slows down for events in a way the provider has no form for"
	case !events:
		what = "slows down for events the provider has no name for"
	default:
		return ""
	}

	return fmt.Sprintf("Surveillance Station's time lapse task with id %d, %q, %s. This resource manages tasks that run all week on a "+
		"schedule; change the task in Surveillance Station (Time Lapse > Edit) or leave it unmanaged.", t.ID, t.Name, what)
}

// timeLapseNameTaken explains why the task own, or a new one when own is -1,
// cannot take name while another of tasks has it, or returns "".
func timeLapseNameTaken(tasks []dsmsurveillancestation.TimeLapse, name string, own int64) string {
	for _, t := range tasks {
		if t.Name != name || t.ID == own {
			continue
		}

		if t.Deleted {
			return fmt.Sprintf("Surveillance Station keeps a deleted time lapse task named %q (id %d) for its videos, and it still "+
				"holds the name. Delete it with its videos in Surveillance Station (Time Lapse), or choose another name.", name, t.ID)
		}

		return fmt.Sprintf("Surveillance Station already has a time lapse task named %q (id %d). The provider never adopts an existing "+
			"task; import it with an import block (id = %q) instead.", name, t.ID, strconv.FormatInt(t.ID, 10))
	}

	return ""
}

// createdTimeLapse returns the task a create of name made: the one of the
// name that is not among before, the tasks listed ahead of the create.
// Surveillance Station keeps the names of tasks unique, so there is at most
// one.
func createdTimeLapse(ctx context.Context, c *client.Client, before []dsmsurveillancestation.TimeLapse, name string) (dsmsurveillancestation.TimeLapse, bool, error) {
	named, err := dsmsurveillancestation.TimeLapsesNamed(ctx, c, name)
	if err != nil {
		return dsmsurveillancestation.TimeLapse{}, false, err
	}

	for _, t := range named {
		known := false

		for _, b := range before {
			known = known || b.ID == t.ID
		}

		if !known {
			return t, true, nil
		}
	}

	return dsmsurveillancestation.TimeLapse{}, false, nil
}

func (r *surveillanceStationTimeLapseTaskResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan surveillanceStationTimeLapseTaskResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	spec, diags := timeLapseSpec(ctx, plan)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	defer dsm.Serialize(c, timeLapseLock)()

	before, err := dsmsurveillancestation.TimeLapses(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station time lapse tasks before create", err)
		return
	}

	if detail := timeLapseNameTaken(before, spec.Name, -1); detail != "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Time lapse task name is taken", detail)
		return
	}

	// Surveillance Station's form sends the camera's name with its id.
	camera, found, err := dsmsurveillancestation.GetCamera(ctx, c, spec.CameraID)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading the camera of the time lapse task", err)
		return
	}

	if !found || camera.Deleted {
		resp.Diagnostics.AddAttributeError(path.Root("camera_id"), "Camera not found",
			fmt.Sprintf("Surveillance Station has no camera with id %d, or keeps it only for its recordings.", spec.CameraID))

		return
	}

	if err := dsmsurveillancestation.CreateTimeLapse(ctx, c, spec, camera.Name); err != nil {
		kit.AddError(&resp.Diagnostics, "Creating Surveillance Station time lapse task", err)

		// The outcome is unknown: read instead of sending the create again.
		if client.OutcomeUnknown(err) {
			r.lostCreate(ctx, before, spec, plan, resp)
		}

		return
	}

	var created *dsmsurveillancestation.TimeLapse

	// A create cannot turn the limit by days off: what differs is written
	// next.
	t, found, err := createdTimeLapse(ctx, c, before, spec.Name)
	if err == nil && found {
		created = &t
		_, err = dsmsurveillancestation.SetTimeLapse(ctx, c, t, spec)
	}

	converged := false

	if err == nil {
		converged, err = kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
			t, found, err := createdTimeLapse(ctx, c, before, spec.Name)
			if found {
				created = &t
			}

			return found && spec.Matches(t), err
		})
	}

	switch {
	case err != nil && created == nil:
		kit.CreatedUnread(&resp.Diagnostics, timeLapseKind, spec.Name, err)
		return
	case err != nil:
		// The task exists, but not as configured: it is saved as tainted,
		// with the error.
		kit.AddError(&resp.Diagnostics, "Configuring Surveillance Station time lapse task after create", err)
	case created == nil:
		resp.Diagnostics.AddError("Surveillance Station accepted the create, but the task did not appear",
			fmt.Sprintf("Surveillance Station answered the create of the time lapse task %q, but does not list it. Check Time Lapse.", spec.Name))

		return
	}

	if !r.setState(ctx, &resp.State, resp.Identity, *created, plan, &resp.Diagnostics) {
		resp.Diagnostics.AddError("Surveillance Station time lapse task created, but not saved to state",
			fmt.Sprintf("Surveillance Station created the time lapse task %q with id %d, but it could not be saved to state. Import it "+
				"with an import block (id = %q), or delete it in Surveillance Station.", spec.Name, created.ID, strconv.FormatInt(created.ID, 10)))

		return
	}

	if !converged && err == nil {
		kit.NotStored(&resp.Diagnostics, timeLapseKind, "settings", false)
	}
}

// lostCreate resolves a create whose outcome is unknown: the task of the name
// that was not listed before is saved, tainted. Anything else leaves nothing
// in state.
func (r *surveillanceStationTimeLapseTaskResource) lostCreate(ctx context.Context, before []dsmsurveillancestation.TimeLapse,
	spec dsmsurveillancestation.TimeLapseSpec, plan surveillanceStationTimeLapseTaskResourceModel, resp *resource.CreateResponse,
) {
	t, found, err := createdTimeLapse(ctx, r.data.Client, before, spec.Name)
	if err == nil && found && !t.Deleted {
		if r.setState(ctx, &resp.State, resp.Identity, t, plan, &resp.Diagnostics) {
			kit.LostReply(&resp.Diagnostics, timeLapseKind, spec.Name, false)
		}

		return
	}

	resp.Diagnostics.AddError("Surveillance Station time lapse task may have been created",
		fmt.Sprintf("Surveillance Station did not confirm the create of the time lapse task %q, and the provider could not tell whether "+
			"it made one, so nothing is in state. Check Time Lapse for a task this create made, and delete or import it: the next "+
			"apply refuses the name while a task has it.", spec.Name))
}

func (r *surveillanceStationTimeLapseTaskResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state surveillanceStationTimeLapseTaskResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	t, found, err := dsmsurveillancestation.FindTimeLapse(ctx, r.data.Client, state.ID.ValueInt64())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station time lapse task", err)
		return
	}

	// A task deleted with its videos kept makes nothing: it is gone.
	if !found || t.Deleted {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, surveillanceStationTimeLapseTaskIdentityModel{ID: state.ID})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	r.setState(ctx, &resp.State, resp.Identity, t, state, &resp.Diagnostics)
}

func (r *surveillanceStationTimeLapseTaskResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state surveillanceStationTimeLapseTaskResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until Surveillance Station has been read, an error keeps the prior
	// state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	spec, diags := timeLapseSpec(ctx, plan)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueInt64()

	defer dsm.Serialize(c, timeLapseLock)()

	all, err := dsmsurveillancestation.TimeLapses(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station time lapse tasks before update", err)
		return
	}

	var current *dsmsurveillancestation.TimeLapse

	for i := range all {
		if all[i].ID == id && !all[i].Deleted {
			current = &all[i]
		}
	}

	if current == nil {
		resp.Diagnostics.AddError("Time lapse task was deleted outside Terraform",
			fmt.Sprintf("Surveillance Station has no time lapse task with id %d any more, or keeps it only for its videos. Refresh, and "+
				"Terraform plans to create it again.", id))

		return
	}

	if detail := timeLapseNameTaken(all, spec.Name, id); detail != "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Time lapse task name is taken", detail)
		return
	}

	_, writeErr := dsmsurveillancestation.SetTimeLapse(ctx, c, *current, spec)

	var updated *dsmsurveillancestation.TimeLapse

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating Surveillance Station time lapse task",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			t, found, err := dsmsurveillancestation.FindTimeLapse(ctx, c, id)
			if found {
				updated = &t
			}

			return found && !t.Deleted && spec.Matches(t), err
		},
		NotStored: "The task reads back differently from the configuration.",
	})

	if updated != nil {
		r.setState(ctx, &resp.State, resp.Identity, *updated, plan, &resp.Diagnostics)
	}
}

func (r *surveillanceStationTimeLapseTaskResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state surveillanceStationTimeLapseTaskResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueInt64()
	keep := state.KeepRecordingsOnDestroy.ValueBool()

	defer dsm.Serialize(c, timeLapseLock)()

	current, found, err := dsmsurveillancestation.FindTimeLapse(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station time lapse task before delete", err)
		return
	}

	// A task already deleted with its videos kept is what a destroy that
	// keeps them leaves.
	if !found || (keep && current.Deleted) {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting Surveillance Station time lapse task",
		Err:     dsmsurveillancestation.DeleteTimeLapse(ctx, c, id, keep),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			t, found, err := dsmsurveillancestation.FindTimeLapse(ctx, c, id)
			return !found || (keep && t.Deleted), err
		},
		NotStored: fmt.Sprintf("The time lapse task with id %d is still there.", id),
	})
}

func (r *surveillanceStationTimeLapseTaskResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		var identity surveillanceStationTimeLapseTaskIdentityModel
		if resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...); resp.Diagnostics.HasError() {
			return
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identity.ID)...)

		return
	}

	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 0 {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("The import ID of a time lapse task is Surveillance Station's id of the task, a number such as 3, not %q.", req.ID))

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// setState writes an observed task to state and identity, and reports whether
// it did. prior gives what Surveillance Station does not hold: what a destroy
// does; a prior without a name is an import, which has the id alone. Only its
// own errors stop it: the caller's diagnostics may already hold the error of
// a write Surveillance Station applied, and state must follow it all the same.
func (r *surveillanceStationTimeLapseTaskResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity,
	t dsmsurveillancestation.TimeLapse, prior surveillanceStationTimeLapseTaskResourceModel, diags *diag.Diagnostics,
) bool {
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	if detail := timeLapseUnmanaged(t, prior.Name.IsNull()); detail != "" {
		own.AddError("Time lapse task is not one this resource manages", detail)
		return false
	}

	schedule := scheduleAllWeek
	if !t.AllWeek {
		schedule = schedulePartWeek
	}

	rate, _ := nameOf(t.FrameRate, dsmsurveillancestation.TimeLapseFrameRates)
	events, _ := dsmsurveillancestation.TimeLapseEventsOf(t.Events)

	eventRate := types.Int64Null()
	if t.EventRate != nil {
		eventRate = types.Int64Value(*t.EventRate)
	}

	own.Append(state.Set(ctx, surveillanceStationTimeLapseTaskResourceModel{
		ID:                      types.Int64Value(t.ID),
		Name:                    types.StringValue(t.Name),
		CameraID:                types.Int64Value(t.CameraID),
		Enabled:                 types.BoolValue(t.Enabled),
		CompressionRate:         types.Int64Value(t.CompressionRate),
		FrameRate:               types.StringValue(rate),
		FileMinutes:             types.Int64Value(t.FileMinutes),
		EventRate:               eventRate,
		Events:                  kit.StringSet(events),
		KeepDays:                types.Int64Value(t.KeepDays),
		KeepSizeGB:              types.Int64Value(t.KeepSizeGB),
		ScheduleMode:            types.StringValue(schedule),
		KeepRecordingsOnDestroy: prior.KeepRecordingsOnDestroy,
	})...)

	if identity != nil {
		own.Append(identity.Set(ctx, surveillanceStationTimeLapseTaskIdentityModel{ID: types.Int64Value(t.ID)})...)
	}

	return !own.HasError()
}

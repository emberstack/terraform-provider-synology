package surveillancestation

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsurveillancestation "github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const cameraKind = "camera"

// cameraLock is the dsm.Serialize key every camera write holds, from the read
// before it to the read that confirms it. Whether Surveillance Station keeps
// camera writes that overlap is not known, and Terraform writes resources in
// parallel.
const cameraLock = "surveillancestation-camera"

// cameraModelSettings are the attributes a model's defaults fill when the
// configuration leaves them unset. Another vendor or model has other defaults.
var cameraModelSettings = []string{
	"channel", "rtsp_protocol", "field_of_view", "resolution", "frame_rate", "bitrate_control", "quality", "constant_bitrate",
	"custom_1_events", "custom_2_events",
}

// cameraViewSettings are those of them a field of view's defaults fill: a
// change of the field of view puts the stream back to them.
var cameraViewSettings = []string{"resolution", "frame_rate", "bitrate_control", "quality", "constant_bitrate"}

var (
	_ resource.ResourceWithConfigure      = (*surveillanceStationCameraResource)(nil)
	_ resource.ResourceWithImportState    = (*surveillanceStationCameraResource)(nil)
	_ resource.ResourceWithIdentity       = (*surveillanceStationCameraResource)(nil)
	_ resource.ResourceWithValidateConfig = (*surveillanceStationCameraResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*surveillanceStationCameraResource)(nil)
)

// NewSurveillanceStationCameraResource returns the synology_surveillancestation_camera
// resource.
func NewSurveillanceStationCameraResource() resource.Resource {
	return &surveillanceStationCameraResource{}
}

type surveillanceStationCameraResource struct {
	data *kit.ProviderData
}

type surveillanceStationCameraResourceModel struct {
	ID                      types.Int64  `tfsdk:"id"`
	Name                    types.String `tfsdk:"name"`
	Host                    types.String `tfsdk:"host"`
	Port                    types.Int64  `tfsdk:"port"`
	Vendor                  types.String `tfsdk:"vendor"`
	Model                   types.String `tfsdk:"model"`
	Username                types.String `tfsdk:"username"`
	PasswordWO              types.String `tfsdk:"password_wo"`
	PasswordWOVersion       types.Int64  `tfsdk:"password_wo_version"`
	HTTPSEnabled            types.Bool   `tfsdk:"https_enabled"`
	Channel                 types.String `tfsdk:"channel"`
	RTSPProtocol            types.String `tfsdk:"rtsp_protocol"`
	FieldOfView             types.String `tfsdk:"field_of_view"`
	Resolution              types.String `tfsdk:"resolution"`
	FrameRate               types.Int64  `tfsdk:"frame_rate"`
	BitrateControl          types.String `tfsdk:"bitrate_control"`
	Quality                 types.Int64  `tfsdk:"quality"`
	ConstantBitrate         types.Int64  `tfsdk:"constant_bitrate"`
	RecordingFileMinutes    types.Int64  `tfsdk:"recording_file_minutes"`
	PreRecordSeconds        types.Int64  `tfsdk:"pre_record_seconds"`
	PostRecordSeconds       types.Int64  `tfsdk:"post_record_seconds"`
	KeepDays                types.Int64  `tfsdk:"keep_days"`
	KeepSizeGB              types.Int64  `tfsdk:"keep_size_gb"`
	RecordingMode           types.String `tfsdk:"recording_mode"`
	Custom1Events           types.Set    `tfsdk:"custom_1_events"`
	Custom2Events           types.Set    `tfsdk:"custom_2_events"`
	Enabled                 types.Bool   `tfsdk:"enabled"`
	KeepRecordingsOnDestroy types.Bool   `tfsdk:"keep_recordings_on_destroy"`
}

type surveillanceStationCameraIdentityModel struct {
	ID types.Int64 `tfsdk:"id"`
}

func (r *surveillanceStationCameraResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_surveillancestation_camera"
}

func (r *surveillanceStationCameraResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	modelDefault := " Left unset, it takes the model's default, also after a change of `vendor` or `model`."
	events := "Each is one of `" + strings.Join(dsmsurveillancestation.EventNames, "`, `") + "`; `digital_input` is the camera's first digital " +
		"input, and the `application_` events are those of the camera's own applications, in the order the camera lists them."

	resp.Schema = schema.Schema{
		Description: "A camera of Surveillance Station (IP Camera): how Surveillance Station reaches it, the stream it records, how " +
			"long recordings are kept and when it records. It needs the Surveillance Station package and a free camera licence. The " +
			"camera is bound to Surveillance Station's id: one deleted there is created again. Surveillance Station stores a camera it " +
			"cannot reach all the same, and answers a create or a change of model only when it has tried to reach it, which can take " +
			"minutes. The password is write-only: it never enters state or plan, and is sent on create and whenever " +
			"`password_wo_version` changes; Surveillance Station never returns it. One recording mode applies to the whole week: " +
			"importing a camera whose schedule differs by time of day, or uses advanced continuous recording, is refused, and a " +
			"managed camera given such a schedule in Surveillance Station is put back to `recording_mode` by the next apply. " +
			"Not managed: a camera defined by a stream path instead of a vendor and model, the live view and " +
			"mobile streams, detection settings, PTZ presets and patrols, and which shared folder holds the recordings. Destroying " +
			"deletes the camera with its recordings, unless `keep_recordings_on_destroy` is set.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Surveillance Station's id of the camera, which binds the resource to it.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Camera name, unique among cameras, those deleted with their recordings kept included. Renamed in place, " +
					"which renames the recording folder too. A name another camera already has is refused: to manage that camera, import it.",
				Required:   true,
				Validators: []validator.String{kit.NotEmpty{}},
			},
			"host": schema.StringAttribute{
				Description: "IP address of the camera. A host name is sent as it is: Surveillance Station decides whether it takes one.",
				Required:    true,
				Validators:  []validator.String{kit.NotEmpty{}},
			},
			"port": schema.Int64Attribute{
				Description: "Port of the camera's web interface, 1 to 65535.",
				Required:    true,
				Validators:  []validator.Int64{kit.Between{1, 65535}},
			},
			"vendor": schema.StringAttribute{
				Description: "Vendor, as Surveillance Station's device pack spells it, such as `HIKVISION`. A vendor and model the " +
					"device pack does not have are refused. Changed in place; the change puts the stream, the protocol and the custom " +
					"events back to the new model's defaults, which the provider then sets again where the configuration names them.",
				Required:   true,
				Validators: []validator.String{kit.NotEmpty{}},
			},
			"model": schema.StringAttribute{
				Description: "Model, as Surveillance Station's device pack spells it, such as `DS-2CD2043G0-I`. Changed in place, like `vendor`.",
				Required:    true,
				Validators:  []validator.String{kit.NotEmpty{}},
			},
			"username": schema.StringAttribute{
				Description: "User name Surveillance Station signs in to the camera with. Defaults to empty.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"password_wo": schema.StringAttribute{
				Description: "Password of `username`, write-only. Sent on create and whenever `password_wo_version` changes.",
				Optional:    true,
				WriteOnly:   true,
				Sensitive:   true,
			},
			"password_wo_version": schema.Int64Attribute{
				Description: "Version of `password_wo`. Change it to send the password again. Setting it on an imported camera sends the password.",
				Optional:    true,
			},
			"https_enabled": schema.BoolAttribute{
				Description: "Whether Surveillance Station talks to the camera over HTTPS. Defaults to false.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"channel": schema.StringAttribute{
				Description:   "Video channel of the camera, a number as text such as `1`. A channel the model does not have is refused." + modelDefault,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"rtsp_protocol": schema.StringAttribute{
				Description: "How the stream travels: `udp`, `tcp`, `http`, `auto_udp` or `auto_tcp`, which try the protocol they name " +
					"first, or `none`." + modelDefault,
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{kit.OneOf(dsmsurveillancestation.RTSPProtocolNames)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"field_of_view": schema.StringAttribute{
				Description: "Field of view, such as `16:9` or `4:3`, of a model that offers a choice; it decides which resolutions the " +
					"model offers. One the model does not have is refused. Changing it puts the stream back to the defaults of the new " +
					"field of view, which the provider then sets again where the configuration names them. Empty for a model without a " +
					"choice." + modelDefault,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"resolution": schema.StringAttribute{
				Description:   "Resolution of the recording stream, such as `1920x1080`. One the model does not offer in its field of view is refused." + modelDefault,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"frame_rate": schema.Int64Attribute{
				Description:   "Frames per second of the recording stream. A rate the model does not offer is refused." + modelDefault,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"bitrate_control": schema.StringAttribute{
				Description: "Bitrate control of the recording stream: `variable`, which `quality` governs, `constant`, which " +
					"`constant_bitrate` governs, `smart` or `none`." + modelDefault,
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{kit.OneOf(dsmsurveillancestation.BitrateControlNames)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"quality": schema.Int64Attribute{
				Description:   "Image quality of a variable bitrate, 1 (lowest) to 5 (highest)." + modelDefault,
				Optional:      true,
				Computed:      true,
				Validators:    []validator.Int64{kit.Between{1, 5}},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"constant_bitrate": schema.Int64Attribute{
				Description:   "Bitrate of a constant bitrate, in kbps." + modelDefault,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"recording_file_minutes": schema.Int64Attribute{
				Description: "Length of one recording file, in minutes. Defaults to 30.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(30),
			},
			"pre_record_seconds": schema.Int64Attribute{
				Description: "Seconds recorded before an event. Defaults to 5.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(5),
			},
			"post_record_seconds": schema.Int64Attribute{
				Description: "Seconds recorded after an event. Defaults to 5.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(5),
			},
			"keep_days": schema.Int64Attribute{
				Description: "Days recordings are kept; older ones are deleted. 0 turns the limit off. Defaults to 30.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(30),
			},
			"keep_size_gb": schema.Int64Attribute{
				Description: "Size the recordings may take, in GB; the oldest are deleted beyond it. 0 turns the limit off. Defaults to 0.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
			},
			"recording_mode": schema.StringAttribute{
				Description: "When the camera records, all week: `continuous`, `motion` (on motion detection), `custom_1` or `custom_2` " +
					"(on the events of `custom_1_events` or `custom_2_events`), or `none`. Defaults to `continuous`. For a schedule " +
					"changed in Surveillance Station, state reads `mixed` (it differs by time of day) or `other` (a mode the provider " +
					"does not write, such as advanced continuous recording); neither can be set, so the next apply writes the " +
					"configured mode for the whole week. To keep such a schedule, ignore changes of `recording_mode` " +
					"(`lifecycle { ignore_changes = [recording_mode] }`): the schedule is then left as it is.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString("continuous"),
				Validators: []validator.String{kit.OneOf(dsmsurveillancestation.ModeNames)},
			},
			"custom_1_events": schema.SetAttribute{
				Description:   "Events that start a recording in the mode `custom_1`. " + events + modelDefault,
				Optional:      true,
				Computed:      true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"custom_2_events": schema.SetAttribute{
				Description:   "Events that start a recording in the mode `custom_2`, named as in `custom_1_events`." + modelDefault,
				Optional:      true,
				Computed:      true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"enabled": schema.BoolAttribute{
				Description: "Whether the camera is on: one that is off records nothing and still takes a licence. Defaults to `true`.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"keep_recordings_on_destroy": schema.BoolAttribute{
				Description: "Whether destroying keeps the recordings. Surveillance Station then keeps the camera as a deleted camera " +
					"that holds them, and its name: a new camera cannot take the name until that one is deleted in Surveillance Station. " +
					"Defaults to false: destroying deletes the recordings.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
		},
	}
}

func (r *surveillanceStationCameraResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.Int64Attribute{
				Description:       "Surveillance Station's id of the camera.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *surveillanceStationCameraResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *surveillanceStationCameraResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config surveillanceStationCameraResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for attribute, set := range map[string]types.Set{"custom_1_events": config.Custom1Events, "custom_2_events": config.Custom2Events} {
		if !kit.Known(set) {
			continue
		}

		if _, err := dsmsurveillancestation.TriggersOf(kit.SetStrings(ctx, set, &resp.Diagnostics)); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root(attribute), "Invalid event",
				err.Error()+": use "+strings.Join(dsmsurveillancestation.EventNames, ", ")+".")
		}
	}

	kit.CheckSecretVersion("password_wo", config.PasswordWO, config.PasswordWOVersion, &resp.Diagnostics)
}

// ModifyPlan leaves the settings a model's defaults fill to the new model when
// the vendor or model changes and the configuration does not name them: the
// change puts them back to the new model's defaults, which are not known until
// Surveillance Station is read. A change of the field of view does the same
// to the stream.
func (r *surveillanceStationCameraResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state, config surveillanceStationCameraResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if kit.SecretRotates(plan.PasswordWOVersion, state.PasswordWOVersion) && config.PasswordWO.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "password_wo_version changed, but password_wo is not set",
			"Set password_wo to the new password, or restore password_wo_version.")
	}

	reset := cameraModelSettings

	switch {
	case !plan.Vendor.Equal(state.Vendor) || !plan.Model.Equal(state.Model):
	case !plan.FieldOfView.Equal(state.FieldOfView):
		reset = cameraViewSettings
	default:
		return
	}

	unset := map[string]bool{
		"channel": config.Channel.IsNull(), "rtsp_protocol": config.RTSPProtocol.IsNull(), "field_of_view": config.FieldOfView.IsNull(),
		"resolution": config.Resolution.IsNull(),
		"frame_rate": config.FrameRate.IsNull(), "bitrate_control": config.BitrateControl.IsNull(), "quality": config.Quality.IsNull(),
		"constant_bitrate": config.ConstantBitrate.IsNull(), "custom_1_events": config.Custom1Events.IsNull(),
		"custom_2_events": config.Custom2Events.IsNull(),
	}

	for _, attribute := range reset {
		if !unset[attribute] {
			continue
		}

		at := path.Root(attribute)

		switch attribute {
		case "frame_rate", "quality", "constant_bitrate":
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, at, types.Int64Unknown())...)
		case "custom_1_events", "custom_2_events":
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, at, types.SetUnknown(types.StringType))...)
		default:
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, at, types.StringUnknown())...)
		}
	}
}

// named returns the pointer to the number names has for a known value, or nil.
func named(v types.String, names map[string]int64) *int64 {
	if !kit.Known(v) {
		return nil
	}

	n, ok := names[v.ValueString()]
	if !ok {
		return nil
	}

	return &n
}

// nameOf returns the name that stands for n, or false.
func nameOf(n int64, names map[string]int64) (string, bool) {
	for name, v := range names {
		if v == n {
			return name, true
		}
	}

	return "", false
}

// cameraSpec builds what a write sends from the plan. A setting that is not
// known is left to Surveillance Station. A plan holds modeMixed or modeOther
// only when the configuration ignores changes of recording_mode, which keeps
// what state read: the schedule is then left as the camera has it.
func cameraSpec(ctx context.Context, plan surveillanceStationCameraResourceModel) (dsmsurveillancestation.CameraSpec, diag.Diagnostics) {
	var diags diag.Diagnostics

	mode, written := dsmsurveillancestation.Modes[plan.RecordingMode.ValueString()]

	spec := dsmsurveillancestation.CameraSpec{
		Name:              plan.Name.ValueString(),
		Host:              plan.Host.ValueString(),
		Port:              plan.Port.ValueInt64(),
		Vendor:            plan.Vendor.ValueString(),
		Model:             plan.Model.ValueString(),
		Username:          plan.Username.ValueString(),
		HTTPS:             plan.HTTPSEnabled.ValueBool(),
		Channel:           kit.StringPtr(plan.Channel),
		RTSPProtocol:      named(plan.RTSPProtocol, dsmsurveillancestation.RTSPProtocols),
		FieldOfView:       kit.StringPtr(plan.FieldOfView),
		Resolution:        kit.StringPtr(plan.Resolution),
		FPS:               kit.Int64Ptr(plan.FrameRate),
		BitrateControl:    named(plan.BitrateControl, dsmsurveillancestation.BitrateControls),
		Quality:           kit.Int64Ptr(plan.Quality),
		ConstantBitrate:   kit.Int64Ptr(plan.ConstantBitrate),
		RecordMinutes:     plan.RecordingFileMinutes.ValueInt64(),
		PreRecordSeconds:  plan.PreRecordSeconds.ValueInt64(),
		PostRecordSeconds: plan.PostRecordSeconds.ValueInt64(),
		KeepDays:          plan.KeepDays.ValueInt64(),
		KeepSizeGB:        plan.KeepSizeGB.ValueInt64(),
		Mode:              mode,
		KeepSchedule:      !written,
	}

	for set, dst := range map[*types.Set]**dsmsurveillancestation.Triggers{&plan.Custom1Events: &spec.Custom1, &plan.Custom2Events: &spec.Custom2} {
		if !kit.Known(*set) {
			continue
		}

		t, err := dsmsurveillancestation.TriggersOf(kit.SetStrings(ctx, *set, &diags))
		if err != nil {
			diags.AddError("Invalid event", err.Error())
			continue
		}

		*dst = &t
	}

	return spec, diags
}

// What recording_mode reads for a schedule that is not one mode the provider
// writes for the whole week: modeMixed for one that differs by time of day,
// modeOther for a mode without a name, such as advanced continuous recording.
// No configuration can name either, so each is a change the next apply puts
// back.
const (
	modeMixed = "mixed"
	modeOther = "other"
)

// recordingMode returns what recording_mode reads for cam's schedule, and
// whether that is a mode the provider writes.
func recordingMode(cam dsmsurveillancestation.Camera) (string, bool) {
	name, named := nameOf(cam.Mode, dsmsurveillancestation.Modes)

	switch {
	case !cam.Uniform:
		return modeMixed, false
	case !named:
		return modeOther, false
	default:
		return name, true
	}
}

// cameraUnmanaged says why Surveillance Station's camera is not one the
// resource manages, or returns "". A schedule the provider does not write
// counts only for a camera that is being imported: the apply after the import
// would replace a schedule someone made by hand. On a managed camera it is
// drift, which state shows and the next apply puts back.
func cameraUnmanaged(cam dsmsurveillancestation.Camera, importing bool) string {
	_, mode := recordingMode(cam)
	mode = mode || !importing

	_, protocol := nameOf(cam.RTSPProtocol, dsmsurveillancestation.RTSPProtocols)
	_, control := nameOf(cam.BitrateControl, dsmsurveillancestation.BitrateControls)
	_, custom1 := cam.Custom1.Names()
	_, custom2 := cam.Custom2.Names()

	var what string

	switch {
	case !mode && !cam.Uniform:
		what = "records in different modes at different times of the week"
	case !mode:
		what = fmt.Sprintf("records in the mode %d, such as advanced continuous recording, which the provider does not manage", cam.Mode)
	case !protocol:
		what = fmt.Sprintf("holds the streaming protocol %d, which the provider has no name for", cam.RTSPProtocol)
	case !control:
		what = fmt.Sprintf("holds the bitrate control %d, which the provider has no name for", cam.BitrateControl)
	case !custom1 || !custom2:
		what = "holds custom events the provider has no name for, or more than its first digital input"
	default:
		return ""
	}

	return fmt.Sprintf("Surveillance Station's camera with id %d, %q, %s. This resource manages one recording mode for the whole week and "+
		"the events it names; change the camera in Surveillance Station (IP Camera > Edit) or leave it unmanaged.", cam.ID, cam.Name, what)
}

// cameraNameTaken explains why the camera own, or a new one when own is -1,
// cannot take name while another of cameras has it, or returns "".
func cameraNameTaken(cameras []dsmsurveillancestation.Listed, name string, own int64) string {
	for _, cam := range cameras {
		if cam.Name != name || cam.ID == own {
			continue
		}

		if cam.Deleted {
			return fmt.Sprintf("Surveillance Station keeps a deleted camera named %q (id %d) for its recordings, and it still holds the "+
				"name. Delete it with its recordings in Surveillance Station (IP Camera, with deleted cameras shown), or choose another name.",
				name, cam.ID)
		}

		return fmt.Sprintf("Surveillance Station already has a camera named %q (id %d). The provider never adopts an existing camera; "+
			"import it with an import block (id = %q) instead.", name, cam.ID, strconv.FormatInt(cam.ID, 10))
	}

	return ""
}

func (r *surveillanceStationCameraResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config surveillanceStationCameraResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	spec, diags := cameraSpec(ctx, plan)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	enabled := plan.Enabled.ValueBool()

	defer dsm.Serialize(c, cameraLock)()

	before, err := dsmsurveillancestation.Cameras(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station cameras before create", err)
		return
	}

	if detail := cameraNameTaken(before, spec.Name, -1); detail != "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Camera name is taken", detail)
		return
	}

	var password client.Secret
	if kit.Known(config.PasswordWO) {
		password = client.NewSecret(config.PasswordWO.ValueString())
	}

	id, err := dsmsurveillancestation.CreateCamera(ctx, c, spec, password)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Creating Surveillance Station camera", err)

		// The outcome is unknown: read instead of sending the create again.
		if client.OutcomeUnknown(err) {
			r.lostCreate(ctx, before, spec, plan, resp)
		}

		return
	}

	var created *dsmsurveillancestation.Camera

	// What a create leaves to the model's defaults, such as a stream the
	// configuration sets in part, and the switch, are written next.
	cam, found, err := dsmsurveillancestation.GetCamera(ctx, c, id)
	if err == nil && found {
		created = &cam

		if _, err = dsmsurveillancestation.SetCamera(ctx, c, cam, spec, client.Secret{}); err == nil && cam.Enabled != enabled {
			err = dsmsurveillancestation.SetCameraEnabled(ctx, c, id, enabled)
		}
	}

	converged := false

	if err == nil {
		converged, err = kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
			cam, found, err := dsmsurveillancestation.GetCamera(ctx, c, id)
			if found {
				created = &cam
			}

			return found && spec.Matches(cam) && cam.Enabled == enabled, err
		})
	}

	switch {
	case err != nil && created == nil:
		kit.CreatedUnread(&resp.Diagnostics, cameraKind, spec.Name, err)
		return
	case err != nil:
		// The camera exists, but not as configured: it is saved as tainted,
		// with the error.
		kit.AddError(&resp.Diagnostics, "Configuring Surveillance Station camera after create", err)
	case created == nil:
		resp.Diagnostics.AddError("Surveillance Station accepted the create, but the camera did not appear",
			fmt.Sprintf("Surveillance Station answered the create of the camera %q with the id %d, but does not have it. Check IP Camera.",
				spec.Name, id))

		return
	}

	if !r.setState(ctx, &resp.State, resp.Identity, *created, plan, &resp.Diagnostics) {
		resp.Diagnostics.AddError("Surveillance Station camera created, but not saved to state",
			fmt.Sprintf("Surveillance Station created the camera %q with id %d, but it could not be saved to state. Import it with an "+
				"import block (id = %q), or delete it in Surveillance Station.", spec.Name, id, strconv.FormatInt(id, 10)))

		return
	}

	if !converged && err == nil {
		kit.NotStored(&resp.Diagnostics, cameraKind, "settings", false)
	}
}

// lostCreate resolves a create whose outcome is unknown: the one camera of
// the name that was not listed before is saved, tainted. Anything else leaves
// nothing in state.
func (r *surveillanceStationCameraResource) lostCreate(ctx context.Context, before []dsmsurveillancestation.Listed, spec dsmsurveillancestation.CameraSpec,
	plan surveillanceStationCameraResourceModel, resp *resource.CreateResponse,
) {
	c := r.data.Client

	named, err := dsmsurveillancestation.CamerasNamed(ctx, c, spec.Name)
	if err == nil && len(named) == 1 && cameraNameTaken(before, spec.Name, -1) == "" {
		cam, found, err := dsmsurveillancestation.GetCamera(ctx, c, named[0].ID)
		if err == nil && found && !cam.Deleted {
			// Null, so a camera kept with terraform untaint gets its
			// password again.
			plan.PasswordWOVersion = types.Int64Null()

			if r.setState(ctx, &resp.State, resp.Identity, cam, plan, &resp.Diagnostics) {
				kit.LostReply(&resp.Diagnostics, cameraKind, spec.Name, false)
			}

			return
		}
	}

	resp.Diagnostics.AddError("Surveillance Station camera may have been created",
		fmt.Sprintf("Surveillance Station did not confirm the create of the camera %q, and the provider could not tell whether it made "+
			"one, so nothing is in state. Surveillance Station answers a create only when it has tried to reach the camera, and may "+
			"still add it. Check IP Camera for a camera this create made, and delete or import it: the next apply refuses the name "+
			"while a camera has it.", spec.Name))
}

func (r *surveillanceStationCameraResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state surveillanceStationCameraResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cam, found, err := dsmsurveillancestation.GetCamera(ctx, r.data.Client, state.ID.ValueInt64())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station camera", err)
		return
	}

	// A camera deleted with its recordings kept records nothing: it is gone.
	if !found || cam.Deleted {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, surveillanceStationCameraIdentityModel{ID: state.ID})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	r.setState(ctx, &resp.State, resp.Identity, cam, state, &resp.Diagnostics)
}

func (r *surveillanceStationCameraResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config surveillanceStationCameraResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until Surveillance Station has been read, an error keeps the prior
	// state: a password that was never sent must not reach state as sent.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	spec, diags := cameraSpec(ctx, plan)
	if resp.Diagnostics.Append(diags...); resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueInt64()
	enabled := plan.Enabled.ValueBool()
	rotate := kit.SecretRotates(plan.PasswordWOVersion, state.PasswordWOVersion)

	if rotate && !kit.Known(config.PasswordWO) {
		resp.Diagnostics.AddAttributeError(path.Root("password_wo"), "password_wo_version changed, but password_wo is not set",
			"Set password_wo to the new password, or restore password_wo_version.")
		return
	}

	defer dsm.Serialize(c, cameraLock)()

	current, found, err := dsmsurveillancestation.GetCamera(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station camera before update", err)
		return
	}

	if !found || current.Deleted {
		resp.Diagnostics.AddError("Camera was deleted outside Terraform",
			fmt.Sprintf("Surveillance Station has no camera with id %d any more, or keeps it only for its recordings. Refresh, and "+
				"Terraform plans to create it again.", id))

		return
	}

	// Surveillance Station refuses a taken name with a code of its own, but
	// only after a change of model was stored: refuse it from the list.
	if spec.Name != current.Name {
		all, err := dsmsurveillancestation.Cameras(ctx, c)
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading Surveillance Station cameras before update", err)
			return
		}

		if detail := cameraNameTaken(all, spec.Name, id); detail != "" {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Camera name is taken", detail)
			return
		}
	}

	var password client.Secret
	if rotate {
		password = client.NewSecret(config.PasswordWO.ValueString())
	}

	_, writeErr := dsmsurveillancestation.SetCamera(ctx, c, current, spec, password)
	if writeErr == nil && current.Enabled != enabled {
		writeErr = dsmsurveillancestation.SetCameraEnabled(ctx, c, id, enabled)
	}

	var updated *dsmsurveillancestation.Camera

	settled := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating Surveillance Station camera",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			cam, found, err := dsmsurveillancestation.GetCamera(ctx, c, id)
			if found {
				updated = &cam
			}

			return found && !cam.Deleted && spec.Matches(cam) && cam.Enabled == enabled, err
		},
		NotStored: "The camera reads back differently from the configuration.",
	})

	if updated == nil {
		return
	}

	// A password is recorded as sent only when the write it went with was
	// accepted.
	if !settled || writeErr != nil {
		plan.PasswordWOVersion = state.PasswordWOVersion
	}

	r.setState(ctx, &resp.State, resp.Identity, *updated, plan, &resp.Diagnostics)
}

func (r *surveillanceStationCameraResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state surveillanceStationCameraResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueInt64()
	keep := state.KeepRecordingsOnDestroy.ValueBool()

	defer dsm.Serialize(c, cameraLock)()

	current, found, err := dsmsurveillancestation.GetCamera(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station camera before delete", err)
		return
	}

	// A camera already deleted with its recordings kept is what a destroy
	// that keeps them leaves.
	if !found || (keep && current.Deleted) {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting Surveillance Station camera",
		Err:     dsmsurveillancestation.DeleteCamera(ctx, c, id, keep),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			cam, found, err := dsmsurveillancestation.GetCamera(ctx, c, id)
			return !found || (keep && cam.Deleted), err
		},
		NotStored: fmt.Sprintf("The camera with id %d is still there.", id),
	})
}

func (r *surveillanceStationCameraResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		var identity surveillanceStationCameraIdentityModel
		if resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...); resp.Diagnostics.HasError() {
			return
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identity.ID)...)

		return
	}

	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 0 {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("The import ID of a camera is Surveillance Station's id of the camera, a number such as 3, not %q.", req.ID))

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// setState writes an observed camera to state and identity, and reports
// whether it did. prior gives what Surveillance Station does not hold: the
// version of the password and what a destroy does; a prior without a name is
// an import, which has the id alone. Only its own errors stop it: the
// caller's diagnostics may already hold the error of a write Surveillance
// Station applied, and state must follow it all the same.
func (r *surveillanceStationCameraResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, cam dsmsurveillancestation.Camera,
	prior surveillanceStationCameraResourceModel, diags *diag.Diagnostics,
) bool {
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	if detail := cameraUnmanaged(cam, prior.Name.IsNull()); detail != "" {
		own.AddError("Camera is not one this resource manages", detail)
		return false
	}

	mode, _ := recordingMode(cam)
	protocol, _ := nameOf(cam.RTSPProtocol, dsmsurveillancestation.RTSPProtocols)
	control, _ := nameOf(cam.BitrateControl, dsmsurveillancestation.BitrateControls)
	custom1, _ := cam.Custom1.Names()
	custom2, _ := cam.Custom2.Names()

	own.Append(state.Set(ctx, surveillanceStationCameraResourceModel{
		ID:                      types.Int64Value(cam.ID),
		Name:                    types.StringValue(cam.Name),
		Host:                    types.StringValue(cam.Host),
		Port:                    types.Int64Value(cam.Port),
		Vendor:                  types.StringValue(cam.Vendor),
		Model:                   types.StringValue(cam.Model),
		Username:                types.StringValue(cam.Username),
		PasswordWO:              types.StringNull(),
		PasswordWOVersion:       prior.PasswordWOVersion,
		HTTPSEnabled:            types.BoolValue(cam.HTTPS),
		Channel:                 types.StringValue(cam.Channel),
		RTSPProtocol:            types.StringValue(protocol),
		FieldOfView:             types.StringValue(cam.FieldOfView),
		Resolution:              types.StringValue(cam.Resolution),
		FrameRate:               types.Int64Value(cam.FPS),
		BitrateControl:          types.StringValue(control),
		Quality:                 types.Int64Value(cam.Quality),
		ConstantBitrate:         types.Int64Value(cam.ConstantBitrate),
		RecordingFileMinutes:    types.Int64Value(cam.RecordMinutes),
		PreRecordSeconds:        types.Int64Value(cam.PreRecordSeconds),
		PostRecordSeconds:       types.Int64Value(cam.PostRecordSeconds),
		KeepDays:                types.Int64Value(cam.KeepDays),
		KeepSizeGB:              types.Int64Value(cam.KeepSizeGB),
		RecordingMode:           types.StringValue(mode),
		Custom1Events:           kit.StringSet(custom1),
		Custom2Events:           kit.StringSet(custom2),
		Enabled:                 types.BoolValue(cam.Enabled),
		KeepRecordingsOnDestroy: prior.KeepRecordingsOnDestroy,
	})...)

	if identity != nil {
		own.Append(identity.Set(ctx, surveillanceStationCameraIdentityModel{ID: types.Int64Value(cam.ID)})...)
	}

	return !own.HasError()
}

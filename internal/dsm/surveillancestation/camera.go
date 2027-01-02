package surveillancestation

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Recording modes: what one half hour of a camera's recording schedule holds.
// Surveillance Station has one more, advanced continuous recording (10), which
// the provider does not write.
const (
	ModeNone       int64 = 0
	ModeContinuous int64 = 1
	ModeMotion     int64 = 2
	ModeCustom1    int64 = 3
	ModeCustom2    int64 = 4
)

// Modes maps the names of the recording modes to Surveillance Station's
// numbers; ModeNames lists them in that order.
var (
	Modes     = map[string]int64{"none": ModeNone, "continuous": ModeContinuous, "motion": ModeMotion, "custom_1": ModeCustom1, "custom_2": ModeCustom2}
	ModeNames = []string{"none", "continuous", "motion", "custom_1", "custom_2"}
)

// RTSPProtocols maps the names of the streaming protocols to Surveillance
// Station's numbers; RTSPProtocolNames lists them in that order. The auto
// ones try the protocol they name first.
var (
	RTSPProtocols     = map[string]int64{"none": 0, "udp": 1, "tcp": 2, "http": 3, "auto_udp": 4, "auto_tcp": 5}
	RTSPProtocolNames = []string{"none", "udp", "tcp", "http", "auto_udp", "auto_tcp"}
)

// BitrateControls maps the names of the bitrate controls to Surveillance
// Station's numbers; BitrateControlNames lists them in that order.
var (
	BitrateControls     = map[string]int64{"none": 0, "variable": 1, "constant": 2, "smart": 4}
	BitrateControlNames = []string{"none", "variable", "constant", "smart"}
)

// scheduleSlots is the length of a recording schedule: 48 half hours for each
// of seven days.
const (
	scheduleDays  = 7
	scheduleSlots = scheduleDays * 48
)

// EventDigitalInput is the event of the camera's first digital input, which
// Surveillance Station keeps apart from the detections, as a mask of inputs.
const EventDigitalInput = "digital_input"

// event is one detection that can start a custom recording: a bit of one of
// the two words Surveillance Station keeps them in.
type event struct {
	name string
	word int
	bit  uint
}

// events are the detections of a custom recording mode, as Surveillance
// Station's own page numbers them. The sixteen application events are those of
// the camera's own applications, in the order the camera lists them.
var events = func() []event {
	out := []event{
		{"motion", 0, 0}, {"tampering", 0, 1}, {"audio", 0, 2}, {"pir", 0, 3}, {"doorbell", 0, 4}, {"door_access", 0, 5},
		{"request_to_exit", 0, 7}, {"door_lock", 0, 8}, {"door_unlock", 0, 9}, {"qr_code", 0, 10},
	}

	for i := range 16 {
		out = append(out, event{"application_" + strconv.Itoa(i), 0, uint(12 + i)})
	}

	return append(out,
		event{"intrusion", 0, 28}, event{"crowd", 0, 29}, event{"loitering", 0, 30}, event{"face", 0, 31},
		event{"face_temperature", 1, 0}, event{"temperature", 1, 1}, event{"high_temperature", 1, 2}, event{"low_temperature", 1, 3},
		event{"unattended_object", 1, 4}, event{"missing_object", 1, 5}, event{"tailgating", 1, 6}, event{"running", 1, 7},
		event{"object", 1, 8}, event{"smoke", 1, 9}, event{"license_plate", 1, 10}, event{"vacancy", 1, 11},
		event{"enter", 1, 12}, event{"exit", 1, 13},
	)
}()

// EventNames lists every event a custom recording mode can name.
var EventNames = func() []string {
	out := []string{EventDigitalInput}
	for _, e := range events {
		out = append(out, e.name)
	}

	return out
}()

// Triggers are the events that start a recording in one of the two custom
// recording modes, as Surveillance Station keeps them.
type Triggers struct {
	// Words hold the detections, one bit each.
	Words [2]int64
	// Inputs is a mask of the camera's digital inputs; 1 is the first.
	Inputs int64
}

// TriggersOf returns the triggers that hold exactly the events named.
func TriggersOf(names []string) (Triggers, error) {
	var t Triggers

	for _, name := range names {
		if name == EventDigitalInput {
			t.Inputs = 1
			continue
		}

		i := slices.IndexFunc(events, func(e event) bool { return e.name == name })
		if i < 0 {
			return Triggers{}, fmt.Errorf("%q is not an event of a custom recording mode", name)
		}

		t.Words[events[i].word] |= 1 << events[i].bit
	}

	return t, nil
}

// Names returns the events t holds, in Surveillance Station's order. It
// reports false when t holds a bit or an input the provider has no name for.
func (t Triggers) Names() ([]string, bool) {
	var (
		out  []string
		left = t.Words
	)

	switch t.Inputs {
	case 0:
	case 1:
		out = append(out, EventDigitalInput)
	default:
		return nil, false
	}

	for _, e := range events {
		if left[e.word]&(1<<e.bit) != 0 {
			out = append(out, e.name)
			left[e.word] &^= 1 << e.bit
		}
	}

	return out, left == [2]int64{}
}

// Listed is one camera of the list.
type Listed struct {
	ID   int64
	Name string
	// Deleted marks a camera that was deleted with its recordings kept: it
	// records nothing, and still holds its name.
	Deleted bool
}

// Cameras returns every camera, those deleted with their recordings kept
// included, sorted by id. Every camera is registered with the write guard
// under its name. A list answered codeNoPrivilege is read again, as GetCamera
// reads a camera.
func Cameras(ctx context.Context, c *client.Client) ([]Listed, error) {
	var data struct {
		Cameras []dsm.Object `json:"cameras"`
	}

	p := client.Params{"blIncludeDeletedCam": true, "privCamType": 1, "basic": true}
	if err := readRetrying(ctx, c, MethodCameraList, p, &data); err != nil {
		return nil, err
	}

	out := make([]Listed, 0, len(data.Cameras))

	for _, o := range data.Cameras {
		id, name := o.Int("id"), o.String("newName")
		if id == nil || name == nil {
			return nil, &client.UnexpectedReplyError{API: MethodCameraList.API, Method: MethodCameraList.Name, What: "a camera lacks its id or newName"}
		}

		c.SeeID(cameraAPI, strconv.FormatInt(*id, 10), *name)

		out = append(out, Listed{ID: *id, Name: *name, Deleted: dsm.IsTrue(o.Bool("deleted"))})
	}

	slices.SortFunc(out, func(a, b Listed) int { return int(a.ID - b.ID) })

	return out, nil
}

// CamerasNamed returns every camera named exactly name.
func CamerasNamed(ctx context.Context, c *client.Client, name string) ([]Listed, error) {
	all, err := Cameras(ctx, c)
	if err != nil {
		return nil, err
	}

	var out []Listed

	for _, cam := range all {
		if cam.Name == name {
			out = append(out, cam)
		}
	}

	return out, nil
}

// Camera is one camera as GetInfo answers it.
type Camera struct {
	ID   int64
	Name string
	// Host is the camera's address.
	Host     string
	Port     int64
	Vendor   string
	Model    string
	Username string
	// HTTPS is whether Surveillance Station talks to the camera over HTTPS.
	HTTPS bool
	// Channel is the video channel, a number as text.
	Channel string
	// RTSPProtocol is a value of RTSPProtocols.
	RTSPProtocol int64
	// FieldOfView is the field of view of a model that offers a choice, such
	// as "16:9", which decides the resolutions it offers; empty for a model
	// without one.
	FieldOfView string

	// The recording stream. BitrateControl is a value of BitrateControls;
	// Quality, 1 to 5, applies to a variable bitrate and ConstantBitrate, in
	// kbps, to a constant one.
	Resolution      string
	FPS             int64
	BitrateControl  int64
	Quality         int64
	ConstantBitrate int64

	// RecordMinutes is the length of one recording file.
	RecordMinutes     int64
	PreRecordSeconds  int64
	PostRecordSeconds int64
	// KeepDays and KeepSizeGB are the two limits of the recordings kept;
	// zero while the limit is off.
	KeepDays   int64
	KeepSizeGB int64

	// Mode is the recording mode of the schedule's first half hour, and
	// Uniform whether every half hour has it.
	Mode    int64
	Uniform bool
	// Custom1 and Custom2 are the triggers of the two custom recording modes.
	Custom1 Triggers
	Custom2 Triggers

	Enabled bool
	// Deleted marks a camera deleted with its recordings kept.
	Deleted bool
	// Status is Surveillance Station's status number, such as 1 for a camera
	// that works and 3 for one that does not answer.
	Status *int64
	// Folder is the name of the recording folder.
	Folder *string
}

// refusedWaits are the waits before a camera-scoped read that was answered
// codeNoPrivilege is sent again.
var refusedWaits = []time.Duration{time.Second, 2 * time.Second, 3 * time.Second}

// readRetrying sends the camera-scoped read m, and sends it again after each
// of refusedWaits while Surveillance Station answers codeNoPrivilege: in the
// same session, since the session is shared and a write on it may be under
// way, and the last time with codeNoPrivilege as a SessionCode, so that the
// client tries a fresh session once if that read is refused too.
func readRetrying(ctx context.Context, c *client.Client, m client.Method, p client.Params, out any) error {
	for attempt := 0; ; attempt++ {
		send := m
		if attempt == len(refusedWaits) {
			send.SessionCodes = []int{codeNoPrivilege}
		}

		err := c.Call(ctx, send, p, out)
		if err == nil || client.ErrorCode(err) != codeNoPrivilege || attempt >= len(refusedWaits) {
			return err
		}

		select {
		case <-ctx.Done():
			return err
		case <-time.After(refusedWaits[attempt]):
		}
	}
}

// GetCamera reads the camera id. It returns found=false when Surveillance
// Station has none under the id. A read answered codeNoPrivilege is sent
// again a few times, a few seconds in all, before the code is reported.
func GetCamera(ctx context.Context, c *client.Client, id int64) (Camera, bool, error) {
	var data struct {
		Cameras []dsm.Object `json:"cameras"`
	}

	p := client.Params{"cameraIds": strconv.FormatInt(id, 10), "privCamType": 1, "blIncludeDeletedCam": true, "basic": true, "camAppInfo": true}

	if err := readRetrying(ctx, c, MethodCameraGetInfo, p, &data); err != nil {
		return Camera{}, false, err
	}

	if len(data.Cameras) == 0 {
		return Camera{}, false, nil
	}

	cam, what := decodeCamera(data.Cameras[0])
	if what == "" && (len(data.Cameras) != 1 || cam.ID != id) {
		what = "the reply is not the one camera asked for"
	}

	if what != "" {
		return Camera{}, false, &client.UnexpectedReplyError{API: MethodCameraGetInfo.API, Method: MethodCameraGetInfo.Name, What: what}
	}

	c.SeeID(cameraAPI, strconv.FormatInt(cam.ID, 10), cam.Name)

	return cam, true, nil
}

// decodeCamera reads one camera of GetInfo, or says what it lacks. Every value
// the provider writes must be there: a camera read without one would compare
// as changed, or be written back with a zero.
func decodeCamera(o dsm.Object) (Camera, string) {
	var detail dsm.Object

	if raw, ok := o["detailInfo"]; !ok || json.Unmarshal(raw, &detail) != nil || detail == nil {
		return Camera{}, "a camera lacks its detailInfo"
	}

	var (
		cam     Camera
		missing []string
	)

	text := func(from dsm.Object, key string) string {
		v := from.String(key)
		if v == nil {
			missing = append(missing, key)
			return ""
		}

		return *v
	}

	number := func(from dsm.Object, key string) int64 {
		v := from.Int(key)
		if v == nil {
			missing = append(missing, key)
			return 0
		}

		return *v
	}

	flag := func(from dsm.Object, key string) bool {
		v := from.Bool(key)
		if v == nil {
			missing = append(missing, key)
			return false
		}

		return *v
	}

	cam.ID = number(o, "id")
	cam.Enabled = flag(o, "enabled")
	cam.Deleted = dsm.IsTrue(o.Bool("deleted"))
	cam.Status = o.Int("status")

	cam.Name = text(detail, "camName")
	cam.Host = text(detail, "camIP")
	cam.Port = number(detail, "camPort")
	cam.Vendor = text(detail, "camVendor")
	cam.Model = text(detail, "camModel")
	cam.Username = text(detail, "camUserName")
	cam.HTTPS = flag(detail, "connectionOverSSL")
	cam.Channel = text(detail, "camChannel")
	cam.RTSPProtocol = number(detail, "camRtspProtocol")
	cam.FieldOfView = text(detail, "camFov")
	cam.Resolution = text(detail, "camResolution")
	cam.FPS = number(detail, "camFps")
	cam.BitrateControl = number(detail, "camRecBitrateCtrl")
	cam.Quality = number(detail, "camQuality")
	cam.ConstantBitrate = number(detail, "camRecCbrBitrate")
	cam.RecordMinutes = number(detail, "camRecTime")
	cam.PreRecordSeconds = number(detail, "camPreRecTime")
	cam.PostRecordSeconds = number(detail, "camPostRecTime")
	cam.Folder = detail.String("camFolder")

	if days := number(detail, "camRotByDate"); flag(detail, "camIsRotByDate") {
		cam.KeepDays = days
	}

	if size := number(detail, "camRotBySpace"); flag(detail, "camIsRotBySpace") {
		cam.KeepSizeGB = size
	}

	var schedule [][]int64
	if err := json.Unmarshal(detail["camSchedule"], &schedule); err != nil || len(schedule) != scheduleDays {
		missing = append(missing, "camSchedule")
	} else {
		cam.Uniform = true

		for _, day := range schedule {
			if len(day) != scheduleSlots/scheduleDays {
				missing = append(missing, "camSchedule")
				break
			}

			for _, mode := range day {
				cam.Uniform = cam.Uniform && mode == schedule[0][0]
			}
		}

		if len(schedule[0]) > 0 {
			cam.Mode = schedule[0][0]
		}
	}

	triggers := func(words, inputs string) Triggers {
		var w []int64
		if err := json.Unmarshal(detail[words], &w); err != nil || len(w) != 2 {
			missing = append(missing, words)
			return Triggers{}
		}

		return Triggers{Words: [2]int64{w[0], w[1]}, Inputs: number(detail, inputs)}
	}

	cam.Custom1 = triggers("custom1DetectArr", "custom1DIDetect")
	cam.Custom2 = triggers("custom2DetectArr", "custom2DIDetect")

	if len(missing) > 0 {
		return Camera{}, "a camera lacks its " + strings.Join(missing, ", ")
	}

	return cam, ""
}

// CameraSpec is a camera as the provider writes it. A nil field is a setting
// the configuration leaves to Surveillance Station: a create does not send it,
// and a change keeps what the camera has.
type CameraSpec struct {
	Name     string
	Host     string
	Port     int64
	Vendor   string
	Model    string
	Username string
	HTTPS    bool

	Channel      *string
	RTSPProtocol *int64
	FieldOfView  *string

	Resolution      *string
	FPS             *int64
	BitrateControl  *int64
	Quality         *int64
	ConstantBitrate *int64

	RecordMinutes     int64
	PreRecordSeconds  int64
	PostRecordSeconds int64
	// KeepDays and KeepSizeGB turn their limit off when zero.
	KeepDays   int64
	KeepSizeGB int64

	// Mode is the recording mode of every half hour of the week. With
	// KeepSchedule, a change leaves the schedule as the camera has it,
	// whatever Mode is: for a camera whose schedule is not one mode the
	// provider writes, which the configuration says to keep. A create writes
	// Mode all the same.
	Mode         int64
	KeepSchedule bool
	Custom1      *Triggers
	Custom2      *Triggers
}

func differs[T comparable](want *T, have T) bool {
	return want != nil && *want != have
}

// streamDiffers reports whether cam's recording stream is not the one s
// describes.
func (s CameraSpec) streamDiffers(cam Camera) bool {
	return differs(s.Resolution, cam.Resolution) || differs(s.FPS, cam.FPS) || differs(s.BitrateControl, cam.BitrateControl) ||
		differs(s.Quality, cam.Quality) || differs(s.ConstantBitrate, cam.ConstantBitrate)
}

// Matches reports whether cam is what s describes.
func (s CameraSpec) Matches(cam Camera) bool {
	return s.Vendor == cam.Vendor && s.Model == cam.Model && !differs(s.FieldOfView, cam.FieldOfView) && len(s.changes(cam)) == 0
}

// schedule is the recordSchedule of a week in one mode.
func (s CameraSpec) schedule() string {
	return strings.Repeat(strconv.FormatInt(s.Mode, 10), scheduleSlots)
}

func pick[T any](want *T, have T) T {
	if want != nil {
		return *want
	}

	return have
}

// stream is the stream1 object of a write: cam's stream with what s sets. It
// is always sent whole, and the bitrate as a number: Surveillance Station
// stores a bitrate sent as text as 0.
func (s CameraSpec) stream(cam Camera) map[string]any {
	return map[string]any{
		"resolution":      pick(s.Resolution, cam.Resolution),
		"fps":             pick(s.FPS, cam.FPS),
		"bitrateCtrl":     pick(s.BitrateControl, cam.BitrateControl),
		"quality":         strconv.FormatInt(pick(s.Quality, cam.Quality), 10),
		"constantBitrate": pick(s.ConstantBitrate, cam.ConstantBitrate),
	}
}

// changes returns the parameters of a Save that turns cam into what s
// describes, the vendor, model and field of view apart: only what differs.
func (s CameraSpec) changes(cam Camera) client.Params {
	p := client.Params{}

	if s.Name != cam.Name {
		p["newName"] = s.Name
	}

	if s.Host != cam.Host {
		p["ip"] = s.Host
	}

	if s.Port != cam.Port {
		p["port"] = s.Port
	}

	if s.Username != cam.Username {
		p["userName"] = s.Username
	}

	if s.HTTPS != cam.HTTPS {
		p["connectionOverSSL"] = s.HTTPS
	}

	if differs(s.Channel, cam.Channel) {
		p["channel"] = *s.Channel
	}

	if differs(s.RTSPProtocol, cam.RTSPProtocol) {
		p["rtspProtocol"] = *s.RTSPProtocol
	}

	if s.streamDiffers(cam) {
		p["stream1"] = s.stream(cam)
	}

	if s.RecordMinutes != cam.RecordMinutes {
		p["recordTime"] = s.RecordMinutes
	}

	if s.PreRecordSeconds != cam.PreRecordSeconds {
		p["preRecordTime"] = s.PreRecordSeconds
	}

	if s.PostRecordSeconds != cam.PostRecordSeconds {
		p["postRecordTime"] = s.PostRecordSeconds
	}

	if s.KeepDays != cam.KeepDays {
		s.keepDays(p)
	}

	if s.KeepSizeGB != cam.KeepSizeGB {
		s.keepSize(p)
	}

	if !s.KeepSchedule && (!cam.Uniform || cam.Mode != s.Mode) {
		p["recordSchedule"] = s.schedule()
	}

	if differs(s.Custom1, cam.Custom1) {
		p["custom1DetectArr"], p["custom1DIDetect"] = s.Custom1.Words[:], s.Custom1.Inputs
	}

	if differs(s.Custom2, cam.Custom2) {
		p["custom2DetectArr"], p["custom2DIDetect"] = s.Custom2.Words[:], s.Custom2.Inputs
	}

	return p
}

// keepDays sets the limit by days: off keeps the number of days the camera
// has.
func (s CameraSpec) keepDays(p client.Params) {
	p["enableRecordingKeepDays"] = s.KeepDays != 0

	if s.KeepDays != 0 {
		p["recordingKeepDays"] = s.KeepDays
	}
}

func (s CameraSpec) keepSize(p client.Params) {
	p["enableRecordingKeepSize"] = s.KeepSizeGB != 0

	if s.KeepSizeGB != 0 {
		p["recordingKeepSize"] = s.KeepSizeGB
	}
}

// CreateCamera creates a camera and returns its id. Surveillance Station
// stores a camera it cannot reach all the same, and answers only when it has
// tried. A stream that spec sets in part is left to the model's defaults: the
// caller reads the camera and writes what still differs. A zero password
// sends an empty one.
func CreateCamera(ctx context.Context, c *client.Client, spec CameraSpec, password client.Secret) (int64, error) {
	m := MethodCameraCreate

	p := client.Params{
		"newName": spec.Name, "ip": spec.Host, "port": spec.Port, "vendor": spec.Vendor, "model": spec.Model,
		"userName": spec.Username, "connectionOverSSL": spec.HTTPS,
		"recordTime": spec.RecordMinutes, "preRecordTime": spec.PreRecordSeconds, "postRecordTime": spec.PostRecordSeconds,
		"recordSchedule": spec.schedule(),
	}

	spec.keepDays(p)
	spec.keepSize(p)

	// Surveillance Station refuses a create that lacks the user name or the
	// password, and takes both empty.
	p["password"] = ""
	if !password.IsZero() {
		p["password"] = password
	}

	if spec.Channel != nil {
		p["channel"] = *spec.Channel
	}

	if spec.RTSPProtocol != nil {
		p["rtspProtocol"] = *spec.RTSPProtocol
	}

	if spec.FieldOfView != nil {
		p["fov"] = *spec.FieldOfView
	}

	if spec.Custom1 != nil {
		p["custom1DetectArr"], p["custom1DIDetect"] = spec.Custom1.Words[:], spec.Custom1.Inputs
	}

	if spec.Custom2 != nil {
		p["custom2DetectArr"], p["custom2DIDetect"] = spec.Custom2.Words[:], spec.Custom2.Inputs
	}

	var data struct {
		Cameras []dsm.Object `json:"cameras"`
	}

	if err := c.Call(ctx, m, p, &data); err != nil {
		return 0, err
	}

	if len(data.Cameras) != 1 || data.Cameras[0].Int("id") == nil {
		return 0, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply does not name the new camera"}
	}

	id := *data.Cameras[0].Int("id")
	c.SeeID(cameraAPI, strconv.FormatInt(id, 10), spec.Name)

	return id, nil
}

// SetCamera changes the camera current, which the caller read, into what spec
// describes, sending only what differs. A change of vendor or model goes
// first, on its own, and then one of the field of view: the first puts the
// field of view, the stream, the protocol and the custom triggers back to the
// model's defaults, the second the stream to those of the field of view, so
// the camera is read again after each before the rest is written. A password
// that is not zero is sent with the user name. It reports whether it sent
// anything.
func SetCamera(ctx context.Context, c *client.Client, current Camera, spec CameraSpec, password client.Secret) (bool, error) {
	m := MethodCameraSet
	sent := false

	// reset sends a change that puts other settings back to defaults, and
	// reads the camera again.
	reset := func(p client.Params) error {
		sent = true
		p["id"] = current.ID

		if err := c.Call(ctx, m, p, nil); err != nil {
			return err
		}

		next, found, err := GetCamera(ctx, c, current.ID)
		if err != nil {
			return err
		}

		if !found {
			return &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the camera is gone after a change of its model or field of view"}
		}

		current = next

		return nil
	}

	if spec.Vendor != current.Vendor || spec.Model != current.Model {
		if err := reset(client.Params{"vendor": spec.Vendor, "model": spec.Model}); err != nil {
			return sent, err
		}
	}

	if differs(spec.FieldOfView, current.FieldOfView) {
		if err := reset(client.Params{"fov": *spec.FieldOfView}); err != nil {
			return sent, err
		}
	}

	p := spec.changes(current)

	if !password.IsZero() {
		p["userName"], p["password"] = spec.Username, password
	}

	if len(p) == 0 {
		return sent, nil
	}

	p["id"] = current.ID

	return true, c.Call(ctx, m, p, nil)
}

// SetCameraEnabled turns the camera id on or off. Surveillance Station
// answers CodeExecuteFailed for an id it does not have.
func SetCameraEnabled(ctx context.Context, c *client.Client, id int64, enabled bool) error {
	m := MethodCameraDisable
	if enabled {
		m = MethodCameraEnable
	}

	return c.Call(ctx, m, client.Params{"idList": strconv.FormatInt(id, 10)}, nil)
}

// DeleteCamera deletes the camera id. With keepRecordings, Surveillance
// Station keeps it as a deleted camera that holds its recordings and its name;
// without, the camera goes with its recordings, a camera deleted earlier with
// its recordings kept included. Surveillance Station answers
// CodeExecuteFailed for an id it does not have.
func DeleteCamera(ctx context.Context, c *client.Client, id int64, keepRecordings bool) error {
	p := client.Params{"idList": strconv.FormatInt(id, 10), "keepRecording": keepRecordings, "blIncludeDeletedCam": !keepRecordings}

	return c.Call(ctx, MethodCameraDelete, p, nil)
}

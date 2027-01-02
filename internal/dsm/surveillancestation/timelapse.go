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

// TimeLapseFrameRates maps the names of a time lapse video's frame rates to
// Surveillance Station's numbers; TimeLapseFrameRateNames lists them from the
// fewest frames to the most. per_second keeps one frame of every second
// recorded.
var (
	TimeLapseFrameRates     = map[string]int64{"per_second": 4, "low": 0, "medium": 1, "high": 2, "best": 3}
	TimeLapseFrameRateNames = []string{"per_second", "low", "medium", "high", "best"}
)

const (
	// timeLapseScheduled is the type of a task that runs on a schedule.
	// Surveillance Station's other type, 1, makes one video of a time range.
	timeLapseScheduled = 2

	// The two ways a task slows down while an event lasts: to a rate of its
	// own, or to the speed of the recording.
	timeLapseReducedCustom   = 0
	timeLapseReducedOriginal = 1

	// What Surveillance Station's form starts a new task with where the
	// provider manages none, and the rates a limit that is off keeps.
	timeLapseDefaultDays        = 180
	timeLapseDefaultSizeGB      = 10
	timeLapseDefaultReducedRate = 60
)

// TimeLapseOriginalSpeed is the event rate of a task that plays an event at
// the speed it was recorded.
const TimeLapseOriginalSpeed = 1

// timeLapseEvent is one event a task can slow down for, with Surveillance
// Station's id.
type timeLapseEvent struct {
	name string
	id   int64
}

// timeLapseEvents are the events a task can slow down for. The names are
// those of a camera's custom events where both have the event.
var timeLapseEvents = func() []timeLapseEvent {
	out := []timeLapseEvent{
		{"motion", 8}, {"audio", 9}, {"tampering", 10}, {"pir", 11}, {EventDigitalInput, 12}, {"external_digital_input", 13},
		{"doorbell", 15}, {"door_access", 16}, {"request_to_exit", 17}, {"door_lock", 18}, {"door_unlock", 19},
	}

	for i := range 16 {
		out = append(out, timeLapseEvent{"application_" + strconv.Itoa(i), int64(24 + i)})
	}

	out = append(out, timeLapseEvent{"intrusion", 43}, timeLapseEvent{"crowd", 44})

	for i, name := range []string{
		"qr_code", "license_plate", "smoke", "vacancy", "object", "loitering", "face", "face_temperature", "temperature",
		"high_temperature", "low_temperature", "unattended_object", "missing_object", "tailgating", "running", "enter", "exit",
	} {
		out = append(out, timeLapseEvent{name, int64(46 + i)})
	}

	return out
}()

// TimeLapseEventNames lists every event a time lapse task can name.
var TimeLapseEventNames = func() []string {
	out := make([]string, 0, len(timeLapseEvents))
	for _, e := range timeLapseEvents {
		out = append(out, e.name)
	}

	return out
}()

// TimeLapseEventIDs returns Surveillance Station's ids of the events named,
// ascending.
func TimeLapseEventIDs(names []string) ([]int64, error) {
	ids := make([]int64, 0, len(names))

	for _, name := range names {
		i := slices.IndexFunc(timeLapseEvents, func(e timeLapseEvent) bool { return e.name == name })
		if i < 0 {
			return nil, fmt.Errorf("%q is not an event of a time lapse task", name)
		}

		ids = append(ids, timeLapseEvents[i].id)
	}

	slices.Sort(ids)

	return slices.Compact(ids), nil
}

// TimeLapseEventsOf returns the names of the event ids. It reports false when
// one has no name the provider knows.
func TimeLapseEventsOf(ids []int64) ([]string, bool) {
	names := make([]string, 0, len(ids))

	for _, id := range ids {
		i := slices.IndexFunc(timeLapseEvents, func(e timeLapseEvent) bool { return e.id == id })
		if i < 0 {
			return nil, false
		}

		names = append(names, timeLapseEvents[i].name)
	}

	return names, true
}

// TimeLapse is one time lapse task of the list.
type TimeLapse struct {
	ID       int64
	Name     string
	CameraID int64
	Enabled  bool
	// Deleted marks a task deleted with its recordings kept: it makes
	// nothing, and still holds its name.
	Deleted bool
	// Scheduled is whether the task runs on a schedule, and AllWeek whether
	// its schedule is every half hour of the week.
	Scheduled bool
	AllWeek   bool
	// CompressionRate is how many times faster than recorded the video
	// plays.
	CompressionRate int64
	// FrameRate is a value of TimeLapseFrameRates.
	FrameRate int64
	// FileMinutes is the length of one time lapse video.
	FileMinutes int64
	// EventRate is the rate the video plays at while an event lasts:
	// TimeLapseOriginalSpeed, a rate of its own, or nil for no change.
	// EventRateKnown is false when Surveillance Station holds a way of
	// slowing down the provider has no form for.
	EventRate      *int64
	EventRateKnown bool
	// Events are the ids of the events the task slows down for, ascending.
	Events []int64
	// KeepDays and KeepSizeGB are the two limits of the videos kept; zero
	// while the limit is off.
	KeepDays   int64
	KeepSizeGB int64
}

// TimeLapses returns every time lapse task, those deleted with their
// recordings kept included, sorted by id. Every task is registered with the
// write guard under its name. A list answered codeNoPrivilege is read again,
// as GetCamera reads a camera.
func TimeLapses(ctx context.Context, c *client.Client) ([]TimeLapse, error) {
	m := MethodTimeLapseList

	var data json.RawMessage

	if err := readRetrying(ctx, c, m, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(m, data, "task")
	if err != nil {
		return nil, err
	}

	out := make([]TimeLapse, 0, len(items))

	for _, o := range items {
		t, what := decodeTimeLapse(o)
		if what != "" {
			return nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: what}
		}

		c.SeeID(timeLapseAPI, strconv.FormatInt(t.ID, 10), t.Name)

		out = append(out, t)
	}

	slices.SortFunc(out, func(a, b TimeLapse) int { return int(a.ID - b.ID) })

	return out, nil
}

// decodeTimeLapse reads one task of the list, or says what it lacks. Every
// value the provider writes must be there.
func decodeTimeLapse(o dsm.Object) (TimeLapse, string) {
	var (
		t       TimeLapse
		missing []string
	)

	number := func(key string) int64 {
		v := o.Int(key)
		if v == nil {
			missing = append(missing, key)
			return 0
		}

		return *v
	}

	flag := func(key string) bool {
		v := o.Bool(key)
		if v == nil {
			missing = append(missing, key)
			return false
		}

		return *v
	}

	text := func(key string) string {
		v := o.String(key)
		if v == nil {
			missing = append(missing, key)
			return ""
		}

		return *v
	}

	t.ID = number("id")
	t.Name = text("name")
	t.CameraID = number("cameraId")
	t.Enabled = flag("enabled")
	t.Deleted = dsm.IsTrue(o.Bool("deleted"))
	t.Scheduled = number("type") == timeLapseScheduled
	t.AllWeek = text("schedule") == strings.Repeat("1", scheduleSlots)
	t.CompressionRate = number("compressFactor")
	t.FrameRate = number("videoSmooth")
	t.FileMinutes = number("trucateMinute")

	if days := number("dayLimit"); flag("blLimitByDate") {
		t.KeepDays = days
	}

	if size := number("sizeLimitGB"); flag("blLimitBySize") {
		t.KeepSizeGB = size
	}

	t.EventRateKnown = true

	switch kind, rate := number("reducedCompType"), number("reducedCompressFactor"); {
	case !flag("blReduceTimeFactor"):
	case kind == timeLapseReducedOriginal:
		original := int64(TimeLapseOriginalSpeed)
		t.EventRate = &original
	case kind == timeLapseReducedCustom:
		t.EventRate = &rate
	default:
		t.EventRateKnown = false
	}

	t.Events = []int64{}

	for _, part := range strings.Split(text("detectMode"), ",") {
		if part == "" {
			continue
		}

		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			missing = append(missing, "detectMode")
			break
		}

		t.Events = append(t.Events, id)
	}

	slices.Sort(t.Events)

	if len(missing) > 0 {
		return TimeLapse{}, "a time lapse task lacks its " + strings.Join(missing, ", ")
	}

	return t, ""
}

// FindTimeLapse returns the task with id, or found=false when the complete
// list does not contain it.
func FindTimeLapse(ctx context.Context, c *client.Client, id int64) (TimeLapse, bool, error) {
	all, err := TimeLapses(ctx, c)
	if err != nil {
		return TimeLapse{}, false, err
	}

	for _, t := range all {
		if t.ID == id {
			return t, true, nil
		}
	}

	return TimeLapse{}, false, nil
}

// TimeLapsesNamed returns every task named exactly name.
func TimeLapsesNamed(ctx context.Context, c *client.Client, name string) ([]TimeLapse, error) {
	all, err := TimeLapses(ctx, c)
	if err != nil {
		return nil, err
	}

	var out []TimeLapse

	for _, t := range all {
		if t.Name == name {
			out = append(out, t)
		}
	}

	return out, nil
}

// TimeLapseSpec is a scheduled time lapse task, running all week, as the
// provider writes it.
type TimeLapseSpec struct {
	Name     string
	CameraID int64
	Enabled  bool

	CompressionRate int64
	FrameRate       int64
	FileMinutes     int64
	// EventRate is TimeLapseOriginalSpeed, a rate of its own, or nil for no
	// change of speed while an event lasts.
	EventRate *int64
	// Events are the ids of the events, ascending.
	Events []int64
	// KeepDays and KeepSizeGB turn their limit off when zero.
	KeepDays   int64
	KeepSizeGB int64
	// KeepSchedule leaves the half hours the task runs in as the task has
	// them: for a task that runs only part of the week, which the
	// configuration says to keep. A create runs all week all the same.
	KeepSchedule bool
}

// Matches reports whether t is what s describes.
func (s TimeLapseSpec) Matches(t TimeLapse) bool {
	sameRate := (s.EventRate == nil) == (t.EventRate == nil) && (s.EventRate == nil || *s.EventRate == *t.EventRate)

	return s.Name == t.Name && s.CameraID == t.CameraID && s.Enabled == t.Enabled && t.Scheduled && (t.AllWeek || s.KeepSchedule) &&
		s.CompressionRate == t.CompressionRate && s.FrameRate == t.FrameRate && s.FileMinutes == t.FileMinutes &&
		t.EventRateKnown && sameRate && slices.Equal(s.Events, t.Events) && s.KeepDays == t.KeepDays && s.KeepSizeGB == t.KeepSizeGB
}

// settings are the parameters of a SaveTask that the provider manages, for a
// new task when create is set. Only a new task is sent its type: a SaveTask
// that names the type keeps the limit by days on. A limit that is off keeps the number Surveillance
// Station has, and so does the rate of an event that does not change the
// speed: an existing task is not sent them, a new one gets the form's. Nor is
// an existing task sent its schedule when KeepSchedule says to leave it.
func (s TimeLapseSpec) settings(create bool) client.Params {
	events := make([]string, 0, len(s.Events))
	for _, id := range s.Events {
		events = append(events, strconv.FormatInt(id, 10))
	}

	p := client.Params{
		"name": s.Name, "enabled": s.Enabled,
		"compressFactor": s.CompressionRate, "videoSmooth": s.FrameRate, "trucateMinute": s.FileMinutes,
		"blReduceTimeFactor": s.EventRate != nil, "detectMode": strings.Join(events, ","),
		"blLimitByDate": s.KeepDays != 0, "blLimitBySize": s.KeepSizeGB != 0,
	}

	if create || !s.KeepSchedule {
		p["schedule"] = strings.Repeat("1", scheduleSlots)
	}

	switch {
	case s.EventRate != nil && *s.EventRate == TimeLapseOriginalSpeed:
		p["reducedCompType"] = timeLapseReducedOriginal
	case s.EventRate != nil:
		p["reducedCompType"], p["reducedCompressFactor"] = timeLapseReducedCustom, *s.EventRate
	}

	if s.KeepDays != 0 {
		p["dayLimit"] = s.KeepDays
	}

	if s.KeepSizeGB != 0 {
		p["sizeLimitGB"] = s.KeepSizeGB
	}

	if !create {
		return p
	}

	p["type"] = timeLapseScheduled

	for key, value := range map[string]any{
		"reducedCompType": timeLapseReducedOriginal, "reducedCompressFactor": timeLapseDefaultReducedRate,
		"dayLimit": timeLapseDefaultDays, "sizeLimitGB": timeLapseDefaultSizeGB,
	} {
		if _, set := p[key]; !set {
			p[key] = value
		}
	}

	return p
}

// CreateTimeLapse creates a task for the camera spec names, whose name
// Surveillance Station's form sends with its id. The answer names no task:
// the caller finds it in the list, by its name, which Surveillance Station
// keeps unique among tasks. It sends everything the form sends: a create that
// lacks a setting stores a zero for it. A create cannot turn the limit by days
// off: the caller reads the task and writes what still differs.
func CreateTimeLapse(ctx context.Context, c *client.Client, spec TimeLapseSpec, cameraName string) error {
	p := spec.settings(true)

	for key, value := range map[string]any{
		"cameraId": spec.CameraID, "cameraName": cameraName, "recStartTime": time.Now().Unix(), "streamProfType": 0,
		"blCustomFolder": false, "customFolder": "", "blRotateFile": true,
	} {
		p[key] = value
	}

	return c.Call(ctx, MethodTimeLapseCreate, p, nil)
}

// SetTimeLapse writes the provider's settings of the task current, which the
// caller read, as spec describes them: all of them, so that none is left to
// what another of them implies, but for a schedule spec says to keep. It never names the camera, which Surveillance
// Station refuses for an existing task. It reports whether it sent anything.
func SetTimeLapse(ctx context.Context, c *client.Client, current TimeLapse, spec TimeLapseSpec) (bool, error) {
	if spec.Matches(current) {
		return false, nil
	}

	p := spec.settings(false)
	p["id"] = current.ID

	return true, c.Call(ctx, MethodTimeLapseSet, p, nil)
}

// DeleteTimeLapse deletes the task id. With keepRecordings, Surveillance
// Station keeps it as a deleted task that holds its videos and its name;
// without, the task goes with its videos, a task deleted earlier with its
// videos kept included. Surveillance Station answers CodeTimeLapseRefused for
// an id it does not have.
func DeleteTimeLapse(ctx context.Context, c *client.Client, id int64, keepRecordings bool) error {
	keep := 0
	if keepRecordings {
		keep = 1
	}

	return c.Call(ctx, MethodTimeLapseDelete, client.Params{"id": strconv.FormatInt(id, 10), "keepRec": keep}, nil)
}

package surveillancestation_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func ptr[T any](v T) *T { return &v }

// contract is how Surveillance Station answers the calls the provider makes
// for a camera. Its cameras sit on documentation addresses, which no camera
// answers on: Surveillance Station stores them all the same.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	name := func(suffix string) string { return dsmtest.Prefix + token + "-" + suffix }
	password := client.NewSecret(dsmtest.Prefix + token)

	licenses, err := surveillancestation.ReadLicenses(ctx, c)
	if err != nil || licenses.Free() < 1 {
		t.Fatalf("licenses = %+v, %v; want one free", licenses, err)
	}

	before, err := surveillancestation.Cameras(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	// A create that leaves every optional setting to Surveillance Station.
	spec := surveillancestation.CameraSpec{
		Name: name("a"), Host: "192.0.2.10", Port: 443, Vendor: "HIKVISION", Model: "DS-2CD2043G0-I", Username: "tfacc", HTTPS: true,
		Channel:       ptr("1"),
		RecordMinutes: 30, PreRecordSeconds: 5, PostRecordSeconds: 5, KeepDays: 30, Mode: surveillancestation.ModeContinuous,
	}

	id, err := surveillancestation.CreateCamera(ctx, c, spec, password)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	for _, b := range before {
		if b.ID == id {
			t.Fatalf("create answered the id %d, which a camera had before", id)
		}
	}

	read := func(what string, want surveillancestation.CameraSpec) surveillancestation.Camera {
		t.Helper()

		got, found, err := surveillancestation.GetCamera(ctx, c, id)
		if err != nil || !found {
			t.Fatalf("%s: get = %v, %v", what, found, err)
		}

		if !want.Matches(got) || got.Deleted {
			t.Fatalf("%s: camera = %+v; want %+v", what, got, want)
		}

		return got
	}

	made := read("after create", spec)

	if made.Channel != "1" || made.RTSPProtocol != surveillancestation.RTSPProtocols["auto_tcp"] || made.Resolution == "" || made.FPS == 0 ||
		made.BitrateControl != surveillancestation.BitrateControls["variable"] || made.Quality == 0 || !made.Enabled || made.Folder == nil {
		t.Errorf("a new camera = %+v; want channel 1, protocol auto_tcp, a stream of a variable bitrate, enabled, and a folder", made)
	}

	if names, ok := made.Custom1.Names(); !ok || len(names) == 0 {
		t.Errorf("custom 1 triggers of a new camera = %+v (%v, %v); want events the provider has names for", made.Custom1, names, ok)
	}

	if listed, err := surveillancestation.CamerasNamed(ctx, c, spec.Name); err != nil || len(listed) != 1 || listed[0].ID != id || listed[0].Deleted {
		t.Fatalf("cameras named %s = %+v, %v; want the new one", spec.Name, listed, err)
	}

	// A name another camera has creates nothing.
	if _, err := surveillancestation.CreateCamera(ctx, c, spec, password); client.ErrorCode(err) != surveillancestation.CodeNameTaken {
		t.Errorf("create of a taken name: %v; want code %d", err, surveillancestation.CodeNameTaken)
	}

	if same, err := surveillancestation.CamerasNamed(ctx, c, spec.Name); err != nil || len(same) != 1 {
		t.Errorf("cameras named %s after a refused create = %+v, %v; want one", spec.Name, same, err)
	}

	// A resolution the model does not offer stores nothing of the write.
	refused := spec
	refused.Resolution, refused.PreRecordSeconds = ptr("1280x720"), 20

	if _, err := surveillancestation.SetCamera(ctx, c, made, refused, client.Secret{}); client.ErrorCode(err) != surveillancestation.CodeUnsupportedStream {
		t.Errorf("set of a resolution the model does not offer: %v; want code %d", err, surveillancestation.CodeUnsupportedStream)
	}

	read("after a refused set", spec)

	// So does a channel the model does not have.
	refused = spec
	refused.Channel, refused.PreRecordSeconds = ptr("5"), 20

	if _, err := surveillancestation.SetCamera(ctx, c, made, refused, client.Secret{}); client.ErrorCode(err) != surveillancestation.CodeUnknownChannel {
		t.Errorf("set of a channel the model does not have: %v; want code %d", err, surveillancestation.CodeUnknownChannel)
	}

	read("after a refused channel", spec)

	// A write of what the camera has sends nothing.
	if sent, err := surveillancestation.SetCamera(ctx, c, made, spec, client.Secret{}); err != nil || sent {
		t.Errorf("set of an unchanged camera = %v, %v; want nothing sent", sent, err)
	}

	// Every setting at once, renamed in place.
	custom1, err := surveillancestation.TriggersOf([]string{"motion", "tampering", "intrusion", "face", "enter", surveillancestation.EventDigitalInput})
	if err != nil {
		t.Fatal(err)
	}

	spec = surveillancestation.CameraSpec{
		Name: name("b"), Host: "192.0.2.11", Port: 8443, Vendor: spec.Vendor, Model: spec.Model, Username: "tfacc2", HTTPS: false,
		Channel: ptr("1"), RTSPProtocol: ptr(surveillancestation.RTSPProtocols["tcp"]),
		Resolution: ptr("2560x1440"), FPS: ptr(made.FPS), BitrateControl: ptr(surveillancestation.BitrateControls["constant"]),
		Quality: ptr(int64(3)), ConstantBitrate: ptr(int64(2048)),
		RecordMinutes: 10, PreRecordSeconds: 10, PostRecordSeconds: 20, KeepDays: 0, KeepSizeGB: 20,
		Mode: surveillancestation.ModeCustom1, Custom1: &custom1, Custom2: &surveillancestation.Triggers{},
	}

	if sent, err := surveillancestation.SetCamera(ctx, c, made, spec, client.NewSecret(dsmtest.Prefix+token+"-2")); err != nil || !sent {
		t.Fatalf("set: %v, %v", sent, err)
	}

	changed := read("after set", spec)

	if names, ok := changed.Custom1.Names(); !ok || len(names) != 6 {
		t.Errorf("custom 1 triggers after set = %v, %v; want the six written", names, ok)
	}

	if gone, err := surveillancestation.CamerasNamed(ctx, c, name("a")); err != nil || len(gone) != 0 {
		t.Errorf("cameras named %s after the rename = %+v, %v; want none", name("a"), gone, err)
	}

	// Another model puts the stream, the protocol and the custom triggers
	// back to its defaults; the write sets what the spec names again.
	spec.Vendor, spec.Model = "D-Link", "DCS-4602EV"
	spec.Resolution, spec.FPS, spec.BitrateControl, spec.Quality, spec.ConstantBitrate = nil, nil, nil, nil, nil
	spec.KeepDays, spec.KeepSizeGB = 45, 0
	spec.Mode = surveillancestation.ModeMotion

	if sent, err := surveillancestation.SetCamera(ctx, c, changed, spec, client.Secret{}); err != nil || !sent {
		t.Fatalf("set of another model: %v, %v", sent, err)
	}

	model := read("after another model", spec)

	if model.FieldOfView != "4:3" || model.Resolution != "640x480" {
		t.Errorf("the other model = %+v; want the field of view 4:3 at 640x480", model)
	}

	// Another field of view offers other resolutions, and puts the stream
	// back to its own defaults first.
	spec.FieldOfView, spec.Resolution, spec.FPS = ptr("16:9"), ptr("1280x720"), ptr(int64(30))

	if sent, err := surveillancestation.SetCamera(ctx, c, model, spec, client.Secret{}); err != nil || !sent {
		t.Fatalf("set of another field of view: %v, %v", sent, err)
	}

	wide := read("after another field of view", spec)

	// One the model does not have changes nothing.
	refused = spec
	refused.FieldOfView = ptr("9:9")

	if _, err := surveillancestation.SetCamera(ctx, c, wide, refused, client.Secret{}); client.ErrorCode(err) != surveillancestation.CodeExecuteFailed {
		t.Errorf("set of a field of view the model does not have: %v; want code %d", err, surveillancestation.CodeExecuteFailed)
	}

	read("after a refused field of view", spec)

	// Off and on.
	for _, enabled := range []bool{false, true} {
		if err := surveillancestation.SetCameraEnabled(ctx, c, id, enabled); err != nil {
			t.Fatalf("enabled %v: %v", enabled, err)
		}

		if got := read("after a switch", spec); got.Enabled != enabled {
			t.Errorf("enabled = %v after it was set to %v", got.Enabled, enabled)
		}
	}

	// Deleted with its recordings kept, the camera stays, deleted, and holds
	// its name.
	if err := surveillancestation.DeleteCamera(ctx, c, id, true); err != nil {
		t.Fatalf("delete, keeping recordings: %v", err)
	}

	if kept, found, err := surveillancestation.GetCamera(ctx, c, id); err != nil || !found || !kept.Deleted || kept.Enabled {
		t.Errorf("camera deleted with its recordings kept = %+v, %v, %v; want it deleted and off", kept, found, err)
	}

	if listed, err := surveillancestation.CamerasNamed(ctx, c, spec.Name); err != nil || len(listed) != 1 || !listed[0].Deleted {
		t.Errorf("cameras named %s = %+v, %v; want the deleted one", spec.Name, listed, err)
	}

	if _, err := surveillancestation.CreateCamera(ctx, c, spec, password); client.ErrorCode(err) != surveillancestation.CodeNameTaken {
		t.Errorf("create of the name a deleted camera holds: %v; want code %d", err, surveillancestation.CodeNameTaken)
	}

	// Deleted with its recordings, it is gone.
	if err := surveillancestation.DeleteCamera(ctx, c, id, false); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, found, err := surveillancestation.GetCamera(ctx, c, id); err != nil || found {
		t.Errorf("get of a deleted camera = %v, %v; want not found", found, err)
	}

	if left, err := surveillancestation.CamerasNamed(ctx, c, spec.Name); err != nil || len(left) != 0 {
		t.Errorf("cameras named %s after delete = %+v, %v; want none", spec.Name, left, err)
	}

	// Writes to an id Surveillance Station does not have.
	spec.Name = name("c")

	if _, err := surveillancestation.SetCamera(ctx, c, changed, spec, client.Secret{}); client.ErrorCode(err) != surveillancestation.CodeNotFound {
		t.Errorf("set of a deleted camera: %v; want code %d", err, surveillancestation.CodeNotFound)
	}

	for what, err := range map[string]error{
		"disable":      surveillancestation.SetCameraEnabled(ctx, c, id, false),
		"enable":       surveillancestation.SetCameraEnabled(ctx, c, id, true),
		"delete again": surveillancestation.DeleteCamera(ctx, c, id, false),
	} {
		if client.ErrorCode(err) != surveillancestation.CodeExecuteFailed {
			t.Errorf("%s of a deleted camera: %v; want code %d", what, err, surveillancestation.CodeExecuteFailed)
		}
	}

	// A model the device pack does not have creates nothing. With a field of
	// view, Surveillance Station answers its general code instead.
	spec.Vendor, spec.Model = "Example", "Model-1"
	spec.FieldOfView, spec.Resolution, spec.FPS = nil, nil, nil

	if _, err := surveillancestation.CreateCamera(ctx, c, spec, password); client.ErrorCode(err) != surveillancestation.CodeUnknownModel {
		t.Errorf("create of an unknown model: %v; want code %d", err, surveillancestation.CodeUnknownModel)
	}

	if left, err := surveillancestation.CamerasNamed(ctx, c, spec.Name); err != nil || len(left) != 0 {
		t.Errorf("cameras named %s after a refused create = %+v, %v; want none", spec.Name, left, err)
	}
}

func TestSurveillanceStationContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.SurveillanceStation.Camera.", "SYNO.SurveillanceStation.Info.")
}

// TestAccSurveillanceStationContract creates, changes and deletes one tfacc- camera.
// It is a plain write test: it changes no setting. It needs a free camera
// licence.
func TestAccSurveillanceStationContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.SurveillanceStationCameras)
	acctest.PreCheckCameraLicense(t, c)

	contract(t, c, token)
}

// timeLapseContract is how Surveillance Station answers the calls the provider
// makes for a time lapse task. Its tasks belong to a camera on a documentation
// address, which records nothing, so they make no video.
func timeLapseContract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	name := func(suffix string) string { return dsmtest.Prefix + token + "-" + suffix }

	camera := surveillancestation.CameraSpec{
		Name: name("cam"), Host: "192.0.2.12", Port: 443, Vendor: "HIKVISION", Model: "DS-2CD2043G0-I", Username: "tfacc",
		RecordMinutes: 30, PreRecordSeconds: 5, PostRecordSeconds: 5, KeepDays: 30, Mode: surveillancestation.ModeContinuous,
	}

	cameraID, err := surveillancestation.CreateCamera(ctx, c, camera, client.Secret{})
	if err != nil {
		t.Fatalf("create camera: %v", err)
	}

	before, err := surveillancestation.TimeLapses(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	// A create answers without an id; the list names the task. It keeps the
	// limit by days on, whatever it is sent.
	spec := surveillancestation.TimeLapseSpec{
		Name: name("a"), CameraID: cameraID, Enabled: true, CompressionRate: 240, FrameRate: surveillancestation.TimeLapseFrameRates["high"],
		FileMinutes: 6, Events: []int64{}, KeepDays: 0, KeepSizeGB: 15,
	}

	if err := surveillancestation.CreateTimeLapse(ctx, c, spec, camera.Name); err != nil {
		t.Fatalf("create: %v", err)
	}

	made, err := surveillancestation.TimeLapsesNamed(ctx, c, spec.Name)
	if err != nil || len(made) != 1 {
		t.Fatalf("tasks named %s = %+v, %v; want the new one", spec.Name, made, err)
	}

	id := made[0].ID

	for _, b := range before {
		if b.ID == id {
			t.Fatalf("the new task has the id %d, which a task had before", id)
		}
	}

	read := func(what string, want surveillancestation.TimeLapseSpec) surveillancestation.TimeLapse {
		t.Helper()

		got, found, err := surveillancestation.FindTimeLapse(ctx, c, id)
		if err != nil || !found {
			t.Fatalf("%s: find = %v, %v", what, found, err)
		}

		if !want.Matches(got) || got.Deleted {
			t.Fatalf("%s: task = %+v; want %+v", what, got, want)
		}

		return got
	}

	created := spec
	created.KeepDays = 180

	current := read("after create", created)

	if sent, err := surveillancestation.SetTimeLapse(ctx, c, current, spec); err != nil || !sent {
		t.Fatalf("set of the limit by days a create left on: %v, %v", sent, err)
	}

	current = read("after the limit by days was turned off", spec)

	// A name another task has creates nothing.
	if err := surveillancestation.CreateTimeLapse(ctx, c, spec, camera.Name); client.ErrorCode(err) != surveillancestation.CodeTimeLapseNameTaken {
		t.Errorf("create of a taken name: %v; want code %d", err, surveillancestation.CodeTimeLapseNameTaken)
	}

	if same, err := surveillancestation.TimeLapsesNamed(ctx, c, spec.Name); err != nil || len(same) != 1 {
		t.Errorf("tasks named %s after a refused create = %+v, %v; want one", spec.Name, same, err)
	}

	// A write of what the task has sends nothing.
	if sent, err := surveillancestation.SetTimeLapse(ctx, c, current, spec); err != nil || sent {
		t.Errorf("set of an unchanged task = %v, %v; want nothing sent", sent, err)
	}

	// Every setting at once, renamed in place and turned off.
	events, err := surveillancestation.TimeLapseEventIDs([]string{"motion", "intrusion", "enter", surveillancestation.EventDigitalInput})
	if err != nil {
		t.Fatal(err)
	}

	spec = surveillancestation.TimeLapseSpec{
		Name: name("b"), CameraID: cameraID, Enabled: false, CompressionRate: 600, FrameRate: surveillancestation.TimeLapseFrameRates["best"],
		FileMinutes: 10, EventRate: ptr(int64(surveillancestation.TimeLapseOriginalSpeed)), Events: events, KeepDays: 0, KeepSizeGB: 20,
	}

	steps := []struct {
		what   string
		change func()
	}{
		{"all settings", func() {}},
		{"an event rate", func() { spec.EventRate, spec.KeepDays, spec.KeepSizeGB = ptr(int64(120)), 30, 0 }},
		{"no change on an event", func() { spec.EventRate, spec.Events, spec.Enabled = nil, []int64{}, true }},
	}

	for _, step := range steps {
		step.change()

		if sent, err := surveillancestation.SetTimeLapse(ctx, c, current, spec); err != nil || !sent {
			t.Fatalf("set of %s: %v, %v", step.what, sent, err)
		}

		current = read("after a set of "+step.what, spec)
	}

	if gone, err := surveillancestation.TimeLapsesNamed(ctx, c, name("a")); err != nil || len(gone) != 0 {
		t.Errorf("tasks named %s after the rename = %+v, %v; want none", name("a"), gone, err)
	}

	// A camera Surveillance Station does not have answers the shared code for
	// a missing privilege.
	gone := camera
	gone.Name, gone.Host = name("gone"), "192.0.2.13"

	goneID, err := surveillancestation.CreateCamera(ctx, c, gone, client.Secret{})
	if err != nil {
		t.Fatalf("create second camera: %v", err)
	}

	if err := surveillancestation.DeleteCamera(ctx, c, goneID, false); err != nil {
		t.Fatalf("delete second camera: %v", err)
	}

	orphan := spec
	orphan.Name, orphan.CameraID = name("orphan"), goneID

	if err := surveillancestation.CreateTimeLapse(ctx, c, orphan, gone.Name); client.ErrorCode(err) != 105 {
		t.Errorf("create for a camera that is gone: %v; want code 105", err)
	}

	// Deleted with its videos kept, the task stays, deleted, and holds its
	// name.
	if err := surveillancestation.DeleteTimeLapse(ctx, c, id, true); err != nil {
		t.Fatalf("delete, keeping videos: %v", err)
	}

	if kept, found, err := surveillancestation.FindTimeLapse(ctx, c, id); err != nil || !found || !kept.Deleted {
		t.Errorf("task deleted with its videos kept = %+v, %v, %v; want it deleted", kept, found, err)
	}

	if err := surveillancestation.CreateTimeLapse(ctx, c, spec, camera.Name); client.ErrorCode(err) != surveillancestation.CodeTimeLapseNameTaken {
		t.Errorf("create of the name a deleted task holds: %v; want code %d", err, surveillancestation.CodeTimeLapseNameTaken)
	}

	// Deleted with its videos, it is gone.
	if err := surveillancestation.DeleteTimeLapse(ctx, c, id, false); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, found, err := surveillancestation.FindTimeLapse(ctx, c, id); err != nil || found {
		t.Errorf("find of a deleted task = %v, %v; want not found", found, err)
	}

	// Writes to an id Surveillance Station does not have.
	spec.Name = name("c")

	if _, err := surveillancestation.SetTimeLapse(ctx, c, current, spec); client.ErrorCode(err) != surveillancestation.CodeTimeLapseNotFound {
		t.Errorf("set of a deleted task: %v; want code %d", err, surveillancestation.CodeTimeLapseNotFound)
	}

	if err := surveillancestation.DeleteTimeLapse(ctx, c, id, false); client.ErrorCode(err) != surveillancestation.CodeTimeLapseRefused {
		t.Errorf("delete again: %v; want code %d", err, surveillancestation.CodeTimeLapseRefused)
	}

	// Deleting a camera deletes none of its tasks.
	if err := surveillancestation.CreateTimeLapse(ctx, c, spec, camera.Name); err != nil {
		t.Fatalf("create of a second task: %v", err)
	}

	if err := surveillancestation.DeleteCamera(ctx, c, cameraID, false); err != nil {
		t.Fatalf("delete camera: %v", err)
	}

	left, err := surveillancestation.TimeLapsesNamed(ctx, c, spec.Name)
	if err != nil || len(left) != 1 || left[0].CameraID != cameraID {
		t.Fatalf("tasks named %s after their camera was deleted = %+v, %v; want the task, still naming the camera", spec.Name, left, err)
	}

	if err := surveillancestation.DeleteTimeLapse(ctx, c, left[0].ID, false); err != nil {
		t.Errorf("delete of the task of a deleted camera: %v", err)
	}
}

func TestSurveillanceStationTimeLapseContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	timeLapseContract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.SurveillanceStation.TimeLapse.")
}

// TestAccSurveillanceStationTimeLapseContract creates, changes and deletes
// tfacc- time lapse tasks of a tfacc- camera. It is a plain write test: it
// changes no setting. It needs a free camera licence.
func TestAccSurveillanceStationTimeLapseContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.SurveillanceStationCameras)
	acctest.PreCheckCameraLicense(t, c)

	timeLapseContract(t, c, token)
}

// notificationContract is how Surveillance Station answers the calls the
// provider makes for its notification filters. It changes two events and puts
// them back.
func notificationContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	read := func(what string) map[int64]int64 {
		t.Helper()

		filters, err := surveillancestation.NotificationFilters(ctx, c)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		out := map[int64]int64{}

		for _, f := range filters {
			if f.Event == "" {
				t.Errorf("%s: the event type %d has no name", what, f.Type)
			}

			out[f.Type] = f.Channels
		}

		return out
	}

	lost, ok1 := surveillancestation.NotificationEventType("camera_connect_lost")
	resumed, ok2 := surveillancestation.NotificationEventType("camera_connect_resumed")

	before := read("list")
	if _, listed := before[lost]; !ok1 || !ok2 || !listed || len(before) < 2 {
		t.Fatalf("filters = %v; want the events of a camera among them", before)
	}

	channels := surveillancestation.NotificationChannels
	all := channels["email"] | channels["sms"] | channels["push"] | channels["webhook"]

	// A write changes the events it names and leaves the others.
	want := map[int64]int64{lost: before[lost] ^ channels["push"], resumed: all}
	if err := surveillancestation.SetNotificationFilters(ctx, c, want); err != nil {
		t.Fatalf("set: %v", err)
	}

	after := read("after set")

	for kind, filter := range after {
		expected, changed := want[kind]
		if !changed {
			expected = before[kind]
		}

		if filter != expected {
			t.Errorf("event type %d = %d after the set; want %d", kind, filter, expected)
		}
	}

	// A type Surveillance Station does not list is ignored.
	if err := surveillancestation.SetNotificationFilters(ctx, c, map[int64]int64{99999: channels["email"]}); err != nil {
		t.Errorf("set of an unlisted type: %v", err)
	}

	if again := read("after a set of an unlisted type"); len(again) != len(after) {
		t.Errorf("%d events after a set of an unlisted type; want %d", len(again), len(after))
	}

	if err := surveillancestation.SetNotificationFilters(ctx, c, map[int64]int64{lost: before[lost], resumed: before[resumed]}); err != nil {
		t.Fatalf("set back: %v", err)
	}

	for kind, filter := range read("after the set back") {
		if filter != before[kind] {
			t.Errorf("event type %d = %d after the set back; want %d", kind, filter, before[kind])
		}
	}
}

func TestSurveillanceStationNotificationContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	notificationContract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.SurveillanceStation.Notification.")
}

// notificationSnapshot puts Surveillance Station's notification filters back
// when the test ends.
func notificationSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (map[int64]int64, error) {
			filters, err := surveillancestation.NotificationFilters(ctx, c)
			out := map[int64]int64{}

			for _, f := range filters {
				out[f.Type] = f.Channels
			}

			return out, err
		},
		func(ctx context.Context, filters map[int64]int64) error {
			return surveillancestation.SetNotificationFilters(ctx, c, filters)
		})
}

// TestAccSurveillanceStationNotificationContract writes Surveillance
// Station's notification filters, so it is a settings test. It needs no
// camera and no licence.
func TestAccSurveillanceStationNotificationContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c := acctest.Client(t)
	notificationSnapshot(t, c)

	notificationContract(t, c)
}

// licenseReads is how Surveillance Station lists its licences, the one part
// of the licence contract a test DSM can run: none may hold a real key.
func licenseReads(t *testing.T, c *client.Client) []surveillancestation.License {
	t.Helper()

	all, err := surveillancestation.ListLicenses(context.Background(), c)
	if err != nil {
		t.Fatalf("ListLicenses: %v", err)
	}

	for _, l := range all {
		if l.Default() != (l.ID == 0) {
			t.Errorf("licence %d: default = %v", l.ID, l.Default())
		}
	}

	return all
}

// TestSurveillanceStationLicenseContract runs the licence calls against the
// fake, compared with what Surveillance Station answered when a real key was
// added, deleted and added again, outside the tests: the one add no
// verification preceded was answered 105, one after a verification added the
// key, and a delete removed it. Its client has no write guard, which refuses every
// licence write.
func TestSurveillanceStationLicenseContract(t *testing.T) {
	t.Parallel()

	const key = "TESTKEY0000000000006"

	f := dsmfake.New(t)
	f.IssueLicenseKey(key, 8)

	recordings := t.TempDir()

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		ShapeDir:           recordings,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	if all := licenseReads(t, c); len(all) != 0 {
		t.Fatalf("licences before the add = %+v, want none: there is no key", all)
	}

	unverified := c.Call(ctx, surveillancestation.MethodLicenseAdd, client.Params{"licenseList": []string{key}, "serverId": 0}, nil)
	if code := client.ErrorCode(unverified); code != 105 {
		t.Fatalf("AddKey before VerifyKey: code %d (%v), want 105", code, unverified)
	}

	if err := surveillancestation.AddLicense(ctx, c, key); err != nil {
		t.Fatalf("AddLicense: %v", err)
	}

	all := licenseReads(t, c)

	l, found := surveillancestation.LicenseWithKey(all, key)
	if !found || l.Quota != 8 || l.InstalledAt == nil {
		t.Fatalf("licences after the add = %+v", all)
	}

	if err := surveillancestation.DeleteLicense(ctx, c, l.ID); err != nil {
		t.Fatalf("DeleteLicense: %v", err)
	}

	if _, found := surveillancestation.LicenseWithKey(licenseReads(t, c), key); found {
		t.Fatal("the licence is still there after the delete")
	}

	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.SurveillanceStation.License.")
}

// TestAccSurveillanceStationLicenseContract only reads: no test DSM may hold
// a real key, and the write guard refuses every licence write.
func TestAccSurveillanceStationLicenseContract(t *testing.T) {
	acctest.PreCheck(t)

	licenseReads(t, acctest.Client(t))
}

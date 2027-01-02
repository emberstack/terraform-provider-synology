package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Surveillance Station's cameras (SYNO.SurveillanceStation.Camera). The fake
// starts without any, and with licences for as many as a test adds. It
// answers as Surveillance Station 9.3.0 does: Save without an id creates a
// camera and names it, with an id it changes what it is sent, a name another
// camera has answers 420, a vendor and model outside its device pack 508, a
// stream the model does not offer 515 with nothing stored, a field of view it
// does not have 400, a change of model puts the field of view, the stream, the
// protocol and the custom triggers back to the model's defaults, and a change
// of the field of view the stream to its defaults. No camera is ever reached. It fails the test on what
// Surveillance Station was never recorded answering: a write to a camera
// deleted with its recordings kept, and a delete that names neither
// keepRecording nor its opposite in blIncludeDeletedCam.

const (
	cameraAPI                  = "SYNO.SurveillanceStation.Camera"
	surveillanceStationInfoAPI = "SYNO.SurveillanceStation.Info"
	timeLapseAPI               = "SYNO.SurveillanceStation.TimeLapse"
	notificationFilterAPI      = "SYNO.SurveillanceStation.Notification.Filter"
	licenseAPI                 = "SYNO.SurveillanceStation.License"

	// cameraLicenses is how many licences the fake says it has. It does not
	// count them: Surveillance Station's refusal of a camera beyond its
	// licences was recorded on another DSM build.
	cameraLicenses = 8
)

// The status numbers of a camera that does not answer, of one turned off and
// of one deleted with its recordings kept.
const (
	cameraStatusDeleted  = 2
	cameraStatusDisabled = 7
	cameraStatusSetting  = 9
)

// cameraDefaultTriggers are the custom triggers of a new camera: motion,
// tampering, audio, PIR and the door events, on the first digital input.
var cameraDefaultTriggers = [2]int64{1983, 0}

// cameraView is what a model offers in one field of view: resolutions and
// frame rates, the default of each first.
type cameraView struct {
	resolutions []string
	frameRates  []int64
}

// cameraModel is what the fake's device pack holds of one model: its fields
// of view, by name, the default one and the default bitrate. A model without a
// choice has the one field of view "".
type cameraModel struct {
	views       map[string]cameraView
	defaultView string
	bitrate     int64
}

// cameraModels is the fake's device pack, by vendor and model.
var cameraModels = map[[2]string]cameraModel{
	{"HIKVISION", "DS-2CD2043G0-I"}: {
		views:   map[string]cameraView{"": {resolutions: []string{"1920x1080", "2560x1440", "2688x1520"}, frameRates: []int64{15, 10, 25}}},
		bitrate: 1000,
	},
	{"D-Link", "DCS-4602EV"}: {
		views: map[string]cameraView{
			"4:3":  {resolutions: []string{"640x480"}, frameRates: []int64{15}},
			"16:9": {resolutions: []string{"800x448", "1280x720", "1920x1080"}, frameRates: []int64{15, 30}},
		},
		defaultView: "4:3",
		bitrate:     1024,
	},
}

var cameraSchedule = regexp.MustCompile(`^[0-9]{336}$`)

type fakeCamera struct {
	id                                       int64
	name, host, vendor, model, username      string
	password                                 string
	port                                     int64
	https                                    bool
	channel, view                            string
	protocol                                 int64
	resolution, quality                      string
	frameRate, bitrateControl, bitrate       int64
	recordMinutes, preSeconds, postSeconds   int64
	keepDaysOn, keepSizeOn, enabled, deleted bool
	keepDays, keepSize                       int64
	schedule                                 string
	custom1, custom2                         [2]int64
	inputs1, inputs2                         int64
}

// reset puts what depends on the model back to its defaults.
func (c *fakeCamera) reset(m cameraModel) {
	c.view, c.bitrateControl, c.quality, c.bitrate = m.defaultView, 1, "5", m.bitrate
	c.resetStream(m)
	c.protocol = 5
	c.custom1, c.custom2, c.inputs1, c.inputs2 = cameraDefaultTriggers, cameraDefaultTriggers, 1, 1
}

// resetStream puts the resolution and frame rate back to the defaults of the
// camera's field of view.
func (c *fakeCamera) resetStream(m cameraModel) {
	c.resolution, c.frameRate = m.views[c.view].resolutions[0], m.views[c.view].frameRates[0]
}

func (c *fakeCamera) status() int {
	switch {
	case c.deleted:
		return cameraStatusDeleted
	case !c.enabled:
		return cameraStatusDisabled
	default:
		return cameraStatusSetting
	}
}

type surveillanceStationState struct {
	cameras map[int64]*fakeCamera
	// last is the highest id given: Surveillance Station never gives an id
	// again.
	last int64

	timeLapses    map[int64]*fakeTimeLapse
	lastTimeLapse int64

	// filters holds how each event the fake lists notifies, by event type.
	filters map[int64]int64

	licenses    map[int64]*fakeLicense
	lastLicense int64
	// issued holds the keys the fake's activation server knows, with the
	// cameras each allows; verified, the keys a VerifyKey took and no AddKey
	// has added since.
	issued   map[string]int64
	verified map[string]bool
}

// surveillanceStation returns Surveillance Station's state. Callers hold f.mu.
func (f *Fake) surveillanceStation() *surveillanceStationState {
	return familyState(f, "surveillancestation", func() *surveillanceStationState {
		s := &surveillanceStationState{
			cameras: map[int64]*fakeCamera{}, timeLapses: map[int64]*fakeTimeLapse{}, filters: map[int64]int64{},
			licenses: map[int64]*fakeLicense{0: {key: defaultLicenseKey, quota: defaultLicenseQuota}},
			issued:   map[string]int64{}, verified: map[string]bool{},
		}
		for _, e := range notificationFilterDefaults {
			s.filters[e[1]] = e[2]
		}

		return s
	})
}

func (s *surveillanceStationState) named(name string) *fakeCamera {
	for _, c := range s.cameras {
		if c.name == name {
			return c
		}
	}

	return nil
}

func (s *surveillanceStationState) add(c *fakeCamera) {
	s.last++
	c.id = s.last
	s.cameras[c.id] = c
}

func init() {
	register(map[string]API{
		cameraAPI:                  {Path: "entry.cgi", MinVersion: 1, MaxVersion: 9, RequestFormat: "JSON"},
		surveillanceStationInfoAPI: {Path: "entry.cgi", MinVersion: 1, MaxVersion: 8, RequestFormat: "JSON"},
		timeLapseAPI:               {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		notificationFilterAPI:      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		licenseAPI:                 {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, _ string, form url.Values) bool {
		f.mu.Lock()
		defer f.mu.Unlock()

		if key == surveillanceStationInfoAPI+".GetInfo" {
			used := 0

			for _, c := range f.surveillanceStation().cameras {
				if !c.deleted {
					used++
				}
			}

			replyOK(w, map[string]any{"cameraNumber": used, "liscenseNumber": cameraLicenses, "maxCameraSupport": 40})

			return true
		}

		if method, ok := strings.CutPrefix(key, timeLapseAPI+"."); ok {
			f.timeLapse(w, method, form)
			return true
		}

		if method, ok := strings.CutPrefix(key, notificationFilterAPI+"."); ok {
			f.notificationFilter(w, method, form)
			return true
		}

		if method, ok := strings.CutPrefix(key, licenseAPI+"."); ok {
			f.license(w, method, form)
			return true
		}

		method, ok := strings.CutPrefix(key, cameraAPI+".")
		if !ok {
			return false
		}

		f.camera(w, method, form)

		return true
	})
}

// cameraFail answers an error the way Surveillance Station does, with two
// empty parameters.
func cameraFail(w http.ResponseWriter, code int) {
	replyFailErrors(w, code, map[string]any{"param1": "", "param2": ""})
}

// cameraIDs reads idList, ids joined by commas as text.
func cameraIDs(form url.Values, key string) ([]int64, bool) {
	text, ok := jsonValue[string](form, key)
	if !ok || text == "" {
		return nil, false
	}

	var ids []int64

	for _, part := range strings.Split(text, ",") {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil, false
		}

		ids = append(ids, id)
	}

	return ids, true
}

// camera serves one method of the camera API. Callers hold f.mu.
func (f *Fake) camera(w http.ResponseWriter, method string, form url.Values) {
	s := f.surveillanceStation()

	switch method {
	case "List":
		cameras := []map[string]any{}

		for _, id := range slices.Sorted(maps.Keys(s.cameras)) {
			c := s.cameras[id]

			cameras = append(cameras, map[string]any{
				"id": c.id, "newName": c.name, "enabled": c.enabled, "deleted": c.deleted, "status": c.status(),
				"ip": c.host, "port": c.port, "vendor": c.vendor, "model": c.model, "userName": c.username,
			})
		}

		replyOK(w, map[string]any{"cameras": cameras})
	case "GetInfo":
		ids, ok := cameraIDs(form, "cameraIds")
		if !ok {
			f.t.Errorf("dsmfake: %s.GetInfo without cameraIds as text", cameraAPI)
			cameraFail(w, 400)

			return
		}

		cameras := []map[string]any{}

		for _, id := range ids {
			if c, found := s.cameras[id]; found {
				cameras = append(cameras, cameraInfo(c))
			}
		}

		replyOK(w, map[string]any{"cameras": cameras})
	case "Save":
		f.saveCamera(w, s, form)
	case "Enable", "Disable":
		ids, ok := cameraIDs(form, "idList")
		if !ok {
			f.t.Errorf("dsmfake: %s.%s without idList as text", cameraAPI, method)
			cameraFail(w, 400)

			return
		}

		for _, id := range ids {
			c, found := s.cameras[id]
			if !found {
				cameraFail(w, 400)
				return
			}

			if c.deleted {
				f.t.Errorf("dsmfake: %s.%s of a camera deleted with its recordings kept, which was never recorded", cameraAPI, method)
			}
		}

		for _, id := range ids {
			s.cameras[id].enabled = method == "Enable"
		}

		replyOK(w, nil)
	case "Delete":
		f.deleteCameras(w, s, form)
	default:
		replyFail(w, 103)
	}
}

// cameraInfo is one camera of GetInfo with camAppInfo: the keys the provider
// reads.
func cameraInfo(c *fakeCamera) map[string]any {
	day := make([]int64, 48)
	schedule := make([][]int64, 0, 7)

	for d := range 7 {
		for slot := range day {
			day[slot] = int64(c.schedule[d*48+slot] - '0')
		}

		schedule = append(schedule, slices.Clone(day))
	}

	return map[string]any{
		"id": c.id, "name": c.name, "host": c.host, "port": c.port, "enabled": c.enabled, "deleted": c.deleted, "status": c.status(),
		"detailInfo": map[string]any{
			"camName": c.name, "camIP": c.host, "camPort": c.port, "camVendor": c.vendor, "camModel": c.model, "camUserName": c.username,
			"camPassWord": "********", "connectionOverSSL": c.https, "camChannel": c.channel, "camRtspProtocol": c.protocol, "camFov": c.view,
			"camResolution": c.resolution, "camFps": c.frameRate, "camRecBitrateCtrl": c.bitrateControl, "camQuality": c.quality,
			"camRecCbrBitrate": c.bitrate, "camRecTime": c.recordMinutes, "camPreRecTime": c.preSeconds, "camPostRecTime": c.postSeconds,
			"camIsRotByDate": c.keepDaysOn, "camRotByDate": c.keepDays, "camIsRotBySpace": c.keepSizeOn, "camRotBySpace": c.keepSize,
			"camSchedule": schedule, "camFolder": c.name,
			"custom1DetectArr": c.custom1[:], "custom1DIDetect": c.inputs1, "custom2DetectArr": c.custom2[:], "custom2DIDetect": c.inputs2,
		},
	}
}

// saveCamera serves Save: a create without an id, otherwise a change of what
// it is sent. It checks everything before it stores anything, as Surveillance
// Station does, and fails the test on a value the provider must never send.
func (f *Fake) saveCamera(w http.ResponseWriter, s *surveillanceStationState, form url.Values) {
	malformed := func(what string) {
		f.t.Errorf("dsmfake: %s.Save %s", cameraAPI, what)
		cameraFail(w, 400)
	}

	var c fakeCamera

	id, update := jsonValue[int64](form, "id")
	if update {
		current, found := s.cameras[id]
		if !found {
			cameraFail(w, 418)
			return
		}

		if current.deleted {
			malformed("of a camera deleted with its recordings kept, which was never recorded")
			return
		}

		c = *current
	} else {
		c = fakeCamera{
			channel: "1", enabled: true, recordMinutes: 30, preSeconds: 5, postSeconds: 5, keepDaysOn: true, keepDays: 30, keepSize: 10,
			schedule: strings.Repeat("1", 336),
		}
	}

	vendor, hasVendor := jsonValue[string](form, "vendor")
	model, hasModel := jsonValue[string](form, "model")

	switch {
	case hasVendor != hasModel:
		malformed("with a vendor without a model, or a model without a vendor")
		return
	case !hasVendor && !update:
		malformed("of a new camera without vendor and model")
		return
	case hasVendor:
		known, found := cameraModels[[2]string{vendor, model}]
		if !found {
			cameraFail(w, 508)
			return
		}

		if !update || vendor != c.vendor || model != c.model {
			c.reset(known)
		}

		c.vendor, c.model = vendor, model
	}

	if name, ok := jsonValue[string](form, "newName"); ok {
		if name == "" {
			malformed("with an empty newName")
			return
		}

		if other := s.named(name); other != nil && other.id != c.id {
			cameraFail(w, 420)
			return
		}

		c.name = name
	} else if !update {
		malformed("of a new camera without newName")
		return
	}

	for key, dst := range map[string]*string{"ip": &c.host, "userName": &c.username, "password": &c.password} {
		if v, ok := jsonValue[string](form, key); ok {
			*dst = v
		}
	}

	for key, dst := range map[string]*int64{
		"port": &c.port, "rtspProtocol": &c.protocol, "recordTime": &c.recordMinutes, "preRecordTime": &c.preSeconds,
		"postRecordTime": &c.postSeconds, "recordingKeepDays": &c.keepDays, "recordingKeepSize": &c.keepSize,
		"custom1DIDetect": &c.inputs1, "custom2DIDetect": &c.inputs2,
	} {
		if _, sent := form[key]; !sent {
			continue
		}

		v, ok := jsonValue[int64](form, key)
		if !ok {
			malformed("with " + key + " that is not a number")
			return
		}

		*dst = v
	}

	for key, dst := range map[string]*bool{
		"connectionOverSSL": &c.https, "enableRecordingKeepDays": &c.keepDaysOn, "enableRecordingKeepSize": &c.keepSizeOn,
	} {
		if v, ok := jsonValue[bool](form, key); ok {
			*dst = v
		}
	}

	for key, dst := range map[string]*[2]int64{"custom1DetectArr": &c.custom1, "custom2DetectArr": &c.custom2} {
		if _, sent := form[key]; !sent {
			continue
		}

		v, ok := jsonValue[[]int64](form, key)
		if !ok || len(v) != 2 {
			malformed("with " + key + " that is not two numbers")
			return
		}

		*dst = [2]int64{v[0], v[1]}
	}

	if channel, ok := jsonValue[string](form, "channel"); ok {
		if channel != "1" {
			cameraFail(w, 510)
			return
		}

		c.channel = channel
	}

	if view, ok := jsonValue[string](form, "fov"); ok && view != c.view {
		model := cameraModels[[2]string{c.vendor, c.model}]
		if _, offered := model.views[view]; !offered {
			cameraFail(w, 400)
			return
		}

		c.view = view
		c.resetStream(model)
	}

	if schedule, ok := jsonValue[string](form, "recordSchedule"); ok {
		if !cameraSchedule.MatchString(schedule) {
			malformed("with a recordSchedule that is not 336 digits")
			return
		}

		c.schedule = schedule
	}

	if _, sent := form["stream1"]; sent {
		if what, code := c.setStream(form); what != "" {
			malformed(what)
			return
		} else if code != 0 {
			cameraFail(w, code)
			return
		}
	}

	if !update && (c.host == "" || c.port == 0) {
		malformed("of a new camera without ip and port")
		return
	}

	// Surveillance Station answers 401, which was never recorded, to a create
	// without a user name or a password; it takes both empty.
	_, hasUser := form["userName"]
	_, hasPassword := form["password"]

	if !update && (!hasUser || !hasPassword) {
		malformed("of a new camera without userName and password")
		return
	}

	if update {
		*s.cameras[id] = c
	} else {
		stored := c
		s.add(&stored)
		c = stored
	}

	replyOK(w, map[string]any{"cameras": []any{map[string]any{
		"id": c.id, "newName": c.name, "ip": c.host, "port": c.port, "vendor": c.vendor, "model": c.model, "userName": c.username,
		"channel": c.channel, "connectionOverSSL": c.https, "status": 3, "fov": c.view,
		"recordTime": c.recordMinutes, "preRecordTime": c.preSeconds, "postRecordTime": c.postSeconds,
		"enableRecordingKeepDays": c.keepDaysOn, "recordingKeepDays": c.keepDays,
		"enableRecordingKeepSize": c.keepSizeOn, "recordingKeepSize": strconv.FormatInt(c.keepSize, 10),
		"recordSchedule": c.schedule,
		"stream1": map[string]any{
			"resolution": c.resolution, "fps": c.frameRate, "bitrateCtrl": c.bitrateControl, "quality": c.quality,
			"constantBitrate": strconv.FormatInt(c.bitrate, 10),
		},
	}}})
}

// setStream reads stream1 into c. It returns what is wrong with a stream the
// provider must never send, or the code Surveillance Station answers a stream
// the model does not offer.
func (c *fakeCamera) setStream(form url.Values) (what string, code int) {
	stream, ok := jsonValue[map[string]any](form, "stream1")
	if !ok {
		return "with a stream1 that is not an object", 0
	}

	resolution, ok1 := stream["resolution"].(string)
	frameRate, ok2 := stream["fps"].(float64)
	control, ok3 := stream["bitrateCtrl"].(float64)
	quality, ok4 := stream["quality"].(string)
	// Surveillance Station stores a bitrate sent as text as 0.
	bitrate, ok5 := stream["constantBitrate"].(float64)

	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || len(stream) != 5 {
		return "with a stream1 that is not resolution and quality as text, and fps, bitrateCtrl and constantBitrate as numbers", 0
	}

	view := cameraModels[[2]string{c.vendor, c.model}].views[c.view]
	level, err := strconv.Atoi(quality)

	if !slices.Contains(view.resolutions, resolution) || !slices.Contains(view.frameRates, int64(frameRate)) || err != nil || level < 1 || level > 5 {
		return "", 515
	}

	c.resolution, c.frameRate, c.bitrateControl, c.quality, c.bitrate = resolution, int64(frameRate), int64(control), quality, int64(bitrate)

	return "", 0
}

// deleteCameras serves Delete. With keepRecording the cameras stay, deleted;
// without, they go.
func (f *Fake) deleteCameras(w http.ResponseWriter, s *surveillanceStationState, form url.Values) {
	ids, ok1 := cameraIDs(form, "idList")
	keep, ok2 := jsonValue[bool](form, "keepRecording")
	withDeleted, ok3 := jsonValue[bool](form, "blIncludeDeletedCam")

	if !ok1 || !ok2 || !ok3 || keep == withDeleted {
		f.t.Errorf("dsmfake: %s.Delete without idList as text, keepRecording and its opposite as blIncludeDeletedCam", cameraAPI)
		cameraFail(w, 400)

		return
	}

	for _, id := range ids {
		c, found := s.cameras[id]
		if !found {
			cameraFail(w, 400)
			return
		}

		if keep && c.deleted {
			f.t.Errorf("dsmfake: %s.Delete, keeping the recordings, of a camera deleted that way before, which was never recorded", cameraAPI)
		}
	}

	for _, id := range ids {
		if keep {
			s.cameras[id].deleted, s.cameras[id].enabled = true, false
		} else {
			delete(s.cameras, id)
		}
	}

	replyOK(w, nil)
}

// AddCamera adds a camera as Surveillance Station's wizard makes one, of a
// model of the fake's device pack, on a documentation address, and returns its
// id.
func (f *Fake) AddCamera(name, vendor, model string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	known, found := cameraModels[[2]string{vendor, model}]
	if !found {
		f.t.Fatalf("dsmfake: AddCamera of %s %s, which the fake's device pack does not have", vendor, model)
	}

	c := &fakeCamera{
		name: name, host: "192.0.2.200", port: 80, vendor: vendor, model: model, username: "admin", channel: "1", enabled: true,
		recordMinutes: 30, preSeconds: 5, postSeconds: 5, keepDaysOn: true, keepDays: 30, keepSize: 10, schedule: strings.Repeat("1", 336),
	}
	c.reset(known)

	f.surveillanceStation().add(c)

	return c.id
}

// Camera returns the camera id as GetInfo's detailInfo answers it, with
// enabled and deleted. It returns nil for an id the fake does not have.
func (f *Fake) Camera(id int64) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, found := f.surveillanceStation().cameras[id]
	if !found {
		return nil
	}

	info := cameraInfo(c)
	out, _ := info["detailInfo"].(map[string]any)
	out["enabled"], out["deleted"] = c.enabled, c.deleted

	return out
}

// CameraIDs returns the ids of the cameras named name, ascending.
func (f *Fake) CameraIDs(name string) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []int64

	for id, c := range f.surveillanceStation().cameras {
		if c.name == name {
			ids = append(ids, id)
		}
	}

	slices.Sort(ids)

	return ids
}

// CameraPassword reports whether the camera id holds the password want. It
// never returns the password.
func (f *Fake) CameraPassword(id int64, want string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, found := f.surveillanceStation().cameras[id]

	return found && c.password == want
}

// ChangeCamera changes the camera id as a change in Surveillance Station's UI
// does: change gets the camera's settings by the names of GetInfo's detailInfo
// (camName, camIP, camPort, camUserName, connectionOverSSL, camRtspProtocol,
// camFov, camResolution, camFps, camRecBitrateCtrl, camQuality, camRecCbrBitrate,
// camRecTime, camPreRecTime, camPostRecTime, camIsRotByDate, camRotByDate,
// camIsRotBySpace, camRotBySpace) and the keys enabled, schedule (336 digits),
// custom1, custom2 (two numbers each), inputs1 and inputs2.
func (f *Fake) ChangeCamera(id int64, changes map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, found := f.surveillanceStation().cameras[id]
	if !found {
		f.t.Fatalf("dsmfake: ChangeCamera of the id %d, which no camera has", id)
	}

	text := map[string]*string{
		"camName": &c.name, "camIP": &c.host, "camUserName": &c.username, "camResolution": &c.resolution, "camQuality": &c.quality,
		"schedule": &c.schedule, "camFov": &c.view,
	}
	number := map[string]*int64{
		"camPort": &c.port, "camRtspProtocol": &c.protocol, "camFps": &c.frameRate, "camRecBitrateCtrl": &c.bitrateControl,
		"camRecCbrBitrate": &c.bitrate, "camRecTime": &c.recordMinutes, "camPreRecTime": &c.preSeconds, "camPostRecTime": &c.postSeconds,
		"camRotByDate": &c.keepDays, "camRotBySpace": &c.keepSize, "inputs1": &c.inputs1, "inputs2": &c.inputs2,
	}
	flag := map[string]*bool{
		"connectionOverSSL": &c.https, "camIsRotByDate": &c.keepDaysOn, "camIsRotBySpace": &c.keepSizeOn, "enabled": &c.enabled,
	}
	words := map[string]*[2]int64{"custom1": &c.custom1, "custom2": &c.custom2}

	for key, value := range changes {
		ok := false

		switch v := value.(type) {
		case string:
			if dst, known := text[key]; known {
				*dst, ok = v, true
			}
		case int:
			if dst, known := number[key]; known {
				*dst, ok = int64(v), true
			}
		case bool:
			if dst, known := flag[key]; known {
				*dst, ok = v, true
			}
		case [2]int64:
			if dst, known := words[key]; known {
				*dst, ok = v, true
			}
		}

		if !ok {
			f.t.Fatalf("dsmfake: ChangeCamera does not take %s as %T", key, value)
		}
	}
}

// RemoveCamera deletes the camera id with its recordings, as a delete in
// Surveillance Station's UI does.
func (f *Fake) RemoveCamera(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.surveillanceStation().cameras, id)
}

// KeepDeletedCamera deletes the camera id with its recordings kept, as a
// delete in Surveillance Station's UI can: the camera stays, deleted, and
// holds its name.
func (f *Fake) KeepDeletedCamera(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if c, found := f.surveillanceStation().cameras[id]; found {
		c.deleted, c.enabled = true, false
	}
}

// Surveillance Station's time lapse tasks (SYNO.SurveillanceStation.TimeLapse).
// The fake starts without any. It answers as Surveillance Station 9.3.0 does:
// SaveTask without an id creates a task and names none, with an id it changes
// what it is sent, a name another task has answers 419, a camera the fake does
// not have 105, and a create keeps the limit by days on whatever it is sent.
// Deleting a camera deletes none of its tasks. It fails the test on what the
// provider must never send: a create that lacks a setting, for which
// Surveillance Station stores a zero, and a write of an existing task that
// names its camera, which Surveillance Station refuses, or its type, which
// keeps the limit by days on.

type fakeTimeLapse struct {
	id, cameraID                             int64
	name, cameraName, schedule, detect       string
	enabled, deleted, reduce, byDate, bySize bool
	rotate                                   bool
	kind, profile, rate, smooth, minutes     int64
	reducedKind, reducedRate, days, sizeGB   int64
	started                                  int64
}

// timeLapseKeys are the parameters a write of an existing task may carry, and
// timeLapseCreateKeys those only a create carries: Surveillance Station's form
// sends all of both for a new task.
var (
	timeLapseKeys = []string{
		"name", "enabled", "schedule", "compressFactor", "videoSmooth", "trucateMinute", "blReduceTimeFactor", "reducedCompType",
		"reducedCompressFactor", "detectMode", "blLimitByDate", "dayLimit", "blLimitBySize", "sizeLimitGB",
	}
	timeLapseCreateKeys = []string{"cameraId", "cameraName", "type", "recStartTime", "streamProfType", "blCustomFolder", "customFolder", "blRotateFile"}
)

func (s *surveillanceStationState) timeLapseNamed(name string) *fakeTimeLapse {
	for _, t := range s.timeLapses {
		if t.name == name {
			return t
		}
	}

	return nil
}

// timeLapse serves one method of the time lapse API. Callers hold f.mu.
func (f *Fake) timeLapse(w http.ResponseWriter, method string, form url.Values) {
	s := f.surveillanceStation()

	switch method {
	case "ListTask":
		tasks := []map[string]any{}

		for _, id := range slices.Sorted(maps.Keys(s.timeLapses)) {
			tasks = append(tasks, timeLapseTask(s.timeLapses[id]))
		}

		replyOK(w, map[string]any{"task": tasks, "total": len(tasks)})
	case "SaveTask":
		f.saveTimeLapse(w, s, form)
	case "DeleteTask":
		ids, ok := cameraIDs(form, "id")
		keep, hasKeep := jsonValue[int64](form, "keepRec")

		if !ok || !hasKeep || (keep != 0 && keep != 1) {
			f.t.Errorf("dsmfake: %s.DeleteTask without id as text and keepRec as 0 or 1", timeLapseAPI)
			cameraFail(w, 401)

			return
		}

		for _, id := range ids {
			if _, found := s.timeLapses[id]; !found {
				cameraFail(w, 401)
				return
			}
		}

		for _, id := range ids {
			if keep == 1 {
				s.timeLapses[id].deleted = true
			} else {
				delete(s.timeLapses, id)
			}
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// timeLapseTask is one task of ListTask: the keys the provider reads, and the
// camera's name.
func timeLapseTask(t *fakeTimeLapse) map[string]any {
	return map[string]any{
		"id": t.id, "name": t.name, "cameraId": t.cameraID, "cameraName": t.cameraName, "enabled": t.enabled, "deleted": t.deleted,
		"type": t.kind, "schedule": t.schedule, "streamProfType": t.profile, "compressFactor": t.rate, "videoSmooth": t.smooth,
		"trucateMinute": t.minutes, "blReduceTimeFactor": t.reduce, "reducedCompType": t.reducedKind, "reducedCompressFactor": t.reducedRate,
		"detectMode": t.detect, "blLimitByDate": t.byDate, "dayLimit": t.days, "blLimitBySize": t.bySize, "sizeLimitGB": t.sizeGB,
		"blRotateFile": t.rotate, "blCustomFolder": false, "customFolder": "", "recStartTime": t.started, "status": 0,
	}
}

// saveTimeLapse serves SaveTask: a create without an id, otherwise a change of
// what it is sent.
func (f *Fake) saveTimeLapse(w http.ResponseWriter, s *surveillanceStationState, form url.Values) {
	malformed := func(what string) {
		f.t.Errorf("dsmfake: %s.SaveTask %s", timeLapseAPI, what)
		cameraFail(w, 401)
	}

	var t fakeTimeLapse

	id, update := jsonValue[int64](form, "id")

	switch {
	case update:
		current, found := s.timeLapses[id]
		if !found {
			cameraFail(w, 400)
			return
		}

		for _, key := range timeLapseCreateKeys {
			if _, sent := form[key]; sent && (key == "cameraId" || key == "cameraName" || key == "type") {
				malformed("of an existing task with " + key + ": Surveillance Station refuses its camera, and its type keeps the limit by days on")
				return
			}
		}

		t = *current
	default:
		for _, key := range slices.Concat(timeLapseKeys, timeLapseCreateKeys) {
			if _, sent := form[key]; !sent {
				malformed("of a new task without " + key + ", for which Surveillance Station stores a zero")
				return
			}
		}
	}

	for key, dst := range map[string]*string{"name": &t.name, "cameraName": &t.cameraName, "schedule": &t.schedule, "detectMode": &t.detect} {
		if _, sent := form[key]; !sent {
			continue
		}

		v, ok := jsonValue[string](form, key)
		if !ok {
			malformed("with " + key + " that is not text")
			return
		}

		*dst = v
	}

	for key, dst := range map[string]*int64{
		"cameraId": &t.cameraID, "type": &t.kind, "streamProfType": &t.profile, "compressFactor": &t.rate, "videoSmooth": &t.smooth,
		"trucateMinute": &t.minutes, "reducedCompType": &t.reducedKind, "reducedCompressFactor": &t.reducedRate, "dayLimit": &t.days,
		"sizeLimitGB": &t.sizeGB, "recStartTime": &t.started,
	} {
		if _, sent := form[key]; !sent {
			continue
		}

		v, ok := jsonValue[int64](form, key)
		if !ok {
			malformed("with " + key + " that is not a number")
			return
		}

		*dst = v
	}

	for key, dst := range map[string]*bool{
		"enabled": &t.enabled, "blReduceTimeFactor": &t.reduce, "blLimitByDate": &t.byDate, "blLimitBySize": &t.bySize, "blRotateFile": &t.rotate,
	} {
		if _, sent := form[key]; !sent {
			continue
		}

		v, ok := jsonValue[bool](form, key)
		if !ok {
			malformed("with " + key + " that is not a switch")
			return
		}

		*dst = v
	}

	if t.name == "" || !cameraSchedule.MatchString(t.schedule) {
		malformed("without a name, or with a schedule that is not 336 digits")
		return
	}

	if other := s.timeLapseNamed(t.name); other != nil && other.id != t.id {
		cameraFail(w, 419)
		return
	}

	if update {
		*s.timeLapses[id] = t
	} else {
		if _, found := s.cameras[t.cameraID]; !found {
			cameraFail(w, 105)
			return
		}

		// A SaveTask that names the type keeps the limit by days on.
		t.byDate = true

		s.lastTimeLapse++
		t.id = s.lastTimeLapse
		s.timeLapses[t.id] = &t
	}

	replyOK(w, map[string]any{"success": true})
}

// AddTimeLapse adds a time lapse task of the camera cameraID as Surveillance
// Station's form makes one: scheduled all week, on, 240 times faster than
// recorded, with a limit of 180 days. It returns the task's id.
func (f *Fake) AddTimeLapse(name string, cameraID int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.surveillanceStation()

	camera, found := s.cameras[cameraID]
	if !found {
		f.t.Fatalf("dsmfake: AddTimeLapse for the camera %d, which the fake does not have", cameraID)
	}

	s.lastTimeLapse++
	s.timeLapses[s.lastTimeLapse] = &fakeTimeLapse{
		id: s.lastTimeLapse, cameraID: cameraID, name: name, cameraName: camera.name, schedule: strings.Repeat("1", 336), enabled: true,
		kind: 2, rate: 240, smooth: 2, minutes: 6, reducedKind: 1, reducedRate: 60, byDate: true, days: 180, sizeGB: 10, rotate: true,
	}

	return s.lastTimeLapse
}

// TimeLapse returns the time lapse task id as ListTask answers it. It returns
// nil for an id the fake does not have.
func (f *Fake) TimeLapse(id int64) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	t, found := f.surveillanceStation().timeLapses[id]
	if !found {
		return nil
	}

	return timeLapseTask(t)
}

// TimeLapseIDs returns the ids of the time lapse tasks named name, ascending.
func (f *Fake) TimeLapseIDs(name string) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []int64

	for id, t := range f.surveillanceStation().timeLapses {
		if t.name == name {
			ids = append(ids, id)
		}
	}

	slices.Sort(ids)

	return ids
}

// ChangeTimeLapse changes the time lapse task id as a change in Surveillance
// Station's UI does: changes gets the task's settings by the names of
// ListTask (name, schedule, detectMode, enabled, blReduceTimeFactor,
// blLimitByDate, blLimitBySize, type, compressFactor, videoSmooth,
// trucateMinute, reducedCompType, reducedCompressFactor, dayLimit and
// sizeLimitGB).
func (f *Fake) ChangeTimeLapse(id int64, changes map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	t, found := f.surveillanceStation().timeLapses[id]
	if !found {
		f.t.Fatalf("dsmfake: ChangeTimeLapse of the id %d, which no task has", id)
	}

	text := map[string]*string{"name": &t.name, "schedule": &t.schedule, "detectMode": &t.detect}
	number := map[string]*int64{
		"type": &t.kind, "compressFactor": &t.rate, "videoSmooth": &t.smooth, "trucateMinute": &t.minutes, "reducedCompType": &t.reducedKind,
		"reducedCompressFactor": &t.reducedRate, "dayLimit": &t.days, "sizeLimitGB": &t.sizeGB,
	}
	flag := map[string]*bool{"enabled": &t.enabled, "blReduceTimeFactor": &t.reduce, "blLimitByDate": &t.byDate, "blLimitBySize": &t.bySize}

	for key, value := range changes {
		ok := false

		switch v := value.(type) {
		case string:
			if dst, known := text[key]; known {
				*dst, ok = v, true
			}
		case int:
			if dst, known := number[key]; known {
				*dst, ok = int64(v), true
			}
		case bool:
			if dst, known := flag[key]; known {
				*dst, ok = v, true
			}
		}

		if !ok {
			f.t.Fatalf("dsmfake: ChangeTimeLapse does not take %s as %T", key, value)
		}
	}
}

// RemoveTimeLapse deletes the time lapse task id with its videos, as a delete
// in Surveillance Station's UI does.
func (f *Fake) RemoveTimeLapse(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.surveillanceStation().timeLapses, id)
}

// KeepDeletedTimeLapse deletes the time lapse task id with its videos kept, as
// a delete in Surveillance Station's UI can: the task stays, deleted, and
// holds its name.
func (f *Fake) KeepDeletedTimeLapse(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t, found := f.surveillanceStation().timeLapses[id]; found {
		t.deleted = true
	}
}

// How Surveillance Station notifies of each event
// (SYNO.SurveillanceStation.Notification.Filter). The fake lists the events a
// fresh Surveillance Station 9.3.0 lists, with its filters: most notify by
// e-mail. Set changes the types it is sent, takes any bits and ignores a type
// the fake does not list, as Surveillance Station does.

// notificationFilterDefaults are the events the fake lists, each its group,
// its type and its filter, in Surveillance Station's order.
var notificationFilterDefaults = [][3]int64{
	{2, 3, 1}, {2, 4, 1}, {2, 5, 5}, {2, 7, 1}, {2, 10, 1}, {2, 11, 1}, {2, 12, 1}, {2, 14, 1}, {2, 15, 1}, {6, 22, 1}, {6, 23, 1},
	{6, 24, 1}, {6, 25, 1}, {6, 26, 1}, {6, 27, 1}, {1, 28, 1}, {1, 29, 1}, {1, 32, 1}, {1, 45, 1}, {1, 102, 1}, {1, 59, 1}, {1, 60, 1},
	{2, 62, 1}, {2, 63, 1}, {2, 64, 1}, {2, 65, 1}, {2, 66, 1}, {13, 82, 0}, {13, 83, 0}, {1, 90, 1}, {14, 106, 1}, {14, 107, 1},
	{14, 108, 1}, {2, 109, 37}, {2, 110, 1}, {2, 111, 1}, {2, 112, 0}, {2, 113, 0}, {2, 114, 1}, {2, 115, 1}, {2, 116, 1}, {2, 117, 1},
	{2, 118, 1}, {2, 119, 1}, {2, 120, 1}, {2, 121, 1}, {2, 122, 5}, {2, 123, 1}, {2, 124, 1}, {2, 125, 1}, {2, 126, 1}, {2, 127, 1},
	{2, 128, 1}, {2, 129, 1}, {2, 130, 1}, {2, 131, 1}, {2, 132, 1}, {2, 133, 1}, {2, 134, 1}, {2, 135, 1}, {2, 136, 1}, {15, 137, 1},
	{15, 138, 1}, {15, 139, 1}, {15, 140, 1},
}

// notificationFilter serves one method of the filter API. Callers hold f.mu.
func (f *Fake) notificationFilter(w http.ResponseWriter, method string, form url.Values) {
	s := f.surveillanceStation()

	switch method {
	case "Get":
		list := make([]map[string]any, 0, len(notificationFilterDefaults))
		for _, e := range notificationFilterDefaults {
			list = append(list, map[string]any{"eventGroupType": e[0], "eventType": e[1], "filter": s.filters[e[1]]})
		}

		replyOK(w, map[string]any{"list": list})
	case "Set":
		for _, key := range paramKeys(form) {
			kind, err := strconv.ParseInt(key, 10, 64)
			filter, ok := jsonValue[int64](form, key)

			if err != nil || !ok {
				f.t.Errorf("dsmfake: %s.Set with %s, which is not an event type with its filter as a number", notificationFilterAPI, key)
				cameraFail(w, 401)

				return
			}

			if _, listed := s.filters[kind]; listed {
				s.filters[kind] = filter
			}
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// NotificationFilter returns the filter of the event type the fake lists, or
// -1 for one it does not list.
func (f *Fake) NotificationFilter(eventType int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	filter, listed := f.surveillanceStation().filters[eventType]
	if !listed {
		return -1
	}

	return filter
}

// SetNotificationFilter sets the filter of an event type the fake lists, as a
// change on Surveillance Station's Rules page does.
func (f *Fake) SetNotificationFilter(eventType, filter int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.surveillanceStation()
	if _, listed := s.filters[eventType]; !listed {
		f.t.Fatalf("dsmfake: SetNotificationFilter of the event type %d, which the fake does not list", eventType)
	}

	s.filters[eventType] = filter
}

// Surveillance Station's camera licences (SYNO.SurveillanceStation.License).
// The fake starts with the entry of the licences the model comes with, and
// its activation server knows only the keys a test issues. It answers as
// Surveillance Station 9.3.0 was seen answering: Load leaves the list out
// while there is no key, VerifyKey gives a key the activation server does not
// know a quota of 0, AddKey answers 105 to a key no VerifyKey took first, as
// the one add sent without a verification was answered (whether Surveillance
// Station needs it is not known), and AddKey and DeleteKey answer with the
// list. The fake fails the test on what
// it would have to guess an error for: an AddKey of a key it holds, and a
// delete of the licences the model comes with or of an id it does not have.

const (
	defaultLicenseKey   = "default"
	defaultLicenseQuota = 2
)

type fakeLicense struct {
	key       string
	quota     int64
	installed int64
}

// license serves one method of the licence API. Callers hold f.mu.
func (f *Fake) license(w http.ResponseWriter, method string, form url.Values) {
	s := f.surveillanceStation()

	switch method {
	case "Load":
		replyOK(w, licenseLoad(s))
	case "VerifyKey", "AddKey":
		keys, ok := jsonValue[[]string](form, "licenseList")
		server, hasServer := jsonValue[int64](form, "serverId")

		if !ok || len(keys) == 0 || !hasServer || server != 0 {
			f.t.Errorf("dsmfake: %s.%s without licenseList as a list of keys and serverId 0", licenseAPI, method)
			replyFault(w, 101)

			return
		}

		if method == "VerifyKey" {
			f.verifyLicenses(w, s, keys)
			return
		}

		for _, key := range keys {
			if !s.verified[key] {
				replyFail(w, 105)
				return
			}

			if s.licenseWithKey(key) != nil {
				f.t.Errorf("dsmfake: %s.AddKey of a key the fake holds; what Surveillance Station answers was never recorded", licenseAPI)
				replyFault(w, licenseActivationFailed)

				return
			}
		}

		for _, key := range keys {
			delete(s.verified, key)
			s.lastLicense++
			s.licenses[s.lastLicense] = &fakeLicense{key: key, quota: s.issued[key], installed: 1767225600 + s.lastLicense}
		}

		load := licenseLoad(s)

		replyOK(w, map[string]any{
			"activationErrorList": "", "activationInvalidList": "", "activationWarningList": "",
			"license": licenseList(s), "license_num": load["license_num"], "key_total": load["key_total"], "key_used": load["key_used"],
			"key_max": load["key_max"], "localKeyTotal": load["localKeyTotal"], "keyPostponedCnt": 0,
		})
	case "DeleteKey":
		ids, ok := cameraIDs(form, "lic_list")
		if !ok {
			f.t.Errorf("dsmfake: %s.DeleteKey without lic_list as ids joined by commas", licenseAPI)
			replyFault(w, 101)

			return
		}

		for _, id := range ids {
			if l, found := s.licenses[id]; !found || l.key == defaultLicenseKey {
				f.t.Errorf("dsmfake: %s.DeleteKey of the licence %d, which the fake does not have or which the model comes "+
					"with; what Surveillance Station answers was never recorded", licenseAPI, id)
				replyFault(w, 400)

				return
			}
		}

		for _, id := range ids {
			delete(s.licenses, id)
		}

		load := licenseLoad(s)

		replyOK(w, map[string]any{
			"license": licenseList(s), "license_num": load["license_num"], "key_total": load["key_total"], "key_used": load["key_used"],
			"key_max": load["key_max"], "localKeyTotal": load["localKeyTotal"], "keyPostponedCnt": 0,
		})
	default:
		replyFail(w, 103)
	}
}

// licenseActivationFailed is Surveillance Station's answer to a key the
// activation server refuses, as its page names it.
const licenseActivationFailed = 441

// verifyLicenses answers VerifyKey: how many cameras the keys allow, each
// key's quota (0 for one the activation server does not know), and no key
// activated too often. A known key is verified for the next AddKey.
func (f *Fake) verifyLicenses(w http.ResponseWriter, s *surveillanceStationState, keys []string) {
	total := int64(0)
	info := []map[string]any{}

	for _, key := range keys {
		quota, issued := s.issued[key]
		if issued {
			s.verified[key] = true
		}

		total += quota
		info = append(info, map[string]any{"quota": quota})
	}

	replyOK(w, map[string]any{"verify_key": total, "keyInfo": info, "blacklist": ""})
}

// licenseList is every licence as Load lists it.
func licenseList(s *surveillanceStationState) []map[string]any {
	list := []map[string]any{}

	for _, id := range slices.Sorted(maps.Keys(s.licenses)) {
		l := s.licenses[id]

		list = append(list, map[string]any{
			"id": id, "key": l.key, "quota": l.quota, "install_date": l.installed, "expired_date": 0,
			"isExpired": false, "isMigrated": false, "ownerDsId": 0,
		})
	}

	return list
}

func (s *surveillanceStationState) licenseWithKey(key string) *fakeLicense {
	for _, l := range s.licenses {
		if strings.EqualFold(l.key, key) {
			return l
		}
	}

	return nil
}

// licenseLoad is Load's answer: every licence, and the counts Surveillance
// Station keeps beside them.
func licenseLoad(s *surveillanceStationState) map[string]any {
	list := licenseList(s)
	total := int64(0)

	for _, l := range s.licenses {
		total += l.quota
	}

	used := 0

	for _, c := range s.cameras {
		if !c.deleted {
			used++
		}
	}

	reply := map[string]any{
		"license_num": len(list), "key_total": total, "key_used": used, "key_max": 40,
		"localKeyTotal": total, "localCamCnt": used, "keyPostponedCnt": 0, "blCMSLosthost": true,
	}

	if len(list) > 1 {
		reply["license"] = list
	}

	return reply
}

// IssueLicenseKey makes key one the fake's activation server knows, allowing
// quota cameras. key is what the provider sends: capitals and digits.
func (f *Fake) IssueLicenseKey(key string, quota int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.surveillanceStation().issued[key] = quota
}

// AddLicense adds key as Surveillance Station's page does, and returns its
// id. The key need not be issued.
func (f *Fake) AddLicense(key string, quota int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.surveillanceStation()
	s.lastLicense++
	s.licenses[s.lastLicense] = &fakeLicense{key: key, quota: quota, installed: 1767225600 + s.lastLicense}

	return s.lastLicense
}

// LicenseIDs returns the ids of the licences the fake holds, the one the model
// comes with included, ascending.
func (f *Fake) LicenseIDs() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Sorted(maps.Keys(f.surveillanceStation().licenses))
}

// LicenseKey returns the key of the licence id, or "" for an id the fake does
// not have.
func (f *Fake) LicenseKey(id int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if l, found := f.surveillanceStation().licenses[id]; found {
		return l.key
	}

	return ""
}

// RemoveLicense deletes the licence id as Surveillance Station's page does.
func (f *Fake) RemoveLicense(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.surveillanceStation().licenses, id)
}

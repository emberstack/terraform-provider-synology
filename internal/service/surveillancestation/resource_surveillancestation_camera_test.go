package surveillancestation_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	cameraAddr = "synology_surveillancestation_camera.test"
	cameraSave = "SYNO.SurveillanceStation.Camera.Save"
)

// cameraConfig is a camera with the given body lines.
func cameraConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_surveillancestation_camera\" \"test\" {\n"+body+"\n}\n")
}

// cameraBasic is a camera named name of the fake's first model, plus more
// lines.
func cameraBasic(name, more string) string {
	return `  name   = "` + name + `"
  host   = "192.0.2.10"
  port   = 443
  vendor = "HIKVISION"
  model  = "DS-2CD2043G0-I"
` + more
}

// wrapped matches text in a diagnostic, whose lines Terraform wraps.
func wrapped(text string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(text), " ", `\s+`))
}

func cameraGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if ids := f.CameraIDs(name); len(ids) != 0 {
			return fmt.Errorf("cameras named %s are still there: %v", name, ids)
		}

		return nil
	}
}

// cameraIs checks the one camera named name as the fake holds it.
func cameraIs(f *dsmfake.Fake, name string, want map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ids := f.CameraIDs(name)
		if len(ids) != 1 {
			return fmt.Errorf("%d cameras named %s", len(ids), name)
		}

		cam := f.Camera(ids[0])

		for k, v := range want {
			if fmt.Sprint(cam[k]) != fmt.Sprint(v) {
				return fmt.Errorf("%s = %v, want %v (%v)", k, cam[k], v, cam)
			}
		}

		return nil
	}
}

func cameraID(f *dsmfake.Fake, name string) func(*terraform.State) (string, error) {
	return func(*terraform.State) (string, error) {
		ids := f.CameraIDs(name)
		if len(ids) != 1 {
			return "", fmt.Errorf("%d cameras named %s", len(ids), name)
		}

		return strconv.FormatInt(ids[0], 10), nil
	}
}

func TestSurveillanceStationCameraLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	id := func() int64 { return f.CameraIDs("tfacc-b")[0] }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.CheckedEnv(t, f)),
		CheckDestroy:             cameraGone(f, "tfacc-b"),
		Steps: []resource.TestStep{
			{
				// Everything optional is left to Surveillance Station.
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  username            = "viewer"
  password_wo         = "first"
  password_wo_version = 1
  https_enabled       = true
`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(cameraAddr, "id"),
					resource.TestCheckResourceAttr(cameraAddr, "channel", "1"),
					resource.TestCheckResourceAttr(cameraAddr, "rtsp_protocol", "auto_tcp"),
					resource.TestCheckResourceAttr(cameraAddr, "resolution", "1920x1080"),
					resource.TestCheckResourceAttr(cameraAddr, "frame_rate", "15"),
					resource.TestCheckResourceAttr(cameraAddr, "bitrate_control", "variable"),
					resource.TestCheckResourceAttr(cameraAddr, "quality", "5"),
					resource.TestCheckResourceAttr(cameraAddr, "recording_file_minutes", "30"),
					resource.TestCheckResourceAttr(cameraAddr, "pre_record_seconds", "5"),
					resource.TestCheckResourceAttr(cameraAddr, "keep_days", "30"),
					resource.TestCheckResourceAttr(cameraAddr, "keep_size_gb", "0"),
					resource.TestCheckResourceAttr(cameraAddr, "recording_mode", "continuous"),
					resource.TestCheckResourceAttr(cameraAddr, "custom_1_events.#", "11"),
					resource.TestCheckResourceAttr(cameraAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(cameraAddr, "keep_recordings_on_destroy", "false"),
					resource.TestCheckNoResourceAttr(cameraAddr, "password_wo"),
					cameraIs(f, "tfacc-a", map[string]any{
						"camIP": "192.0.2.10", "camPort": 443, "camUserName": "viewer", "connectionOverSSL": true, "enabled": true,
						"camIsRotByDate": true, "camRotByDate": 30, "camIsRotBySpace": false,
					}),
					func(*terraform.State) error {
						if !f.CameraPassword(f.CameraIDs("tfacc-a")[0], "first") {
							return fmt.Errorf("the camera does not hold the password sent on create")
						}

						return nil
					},
				),
			},
			{
				ResourceName:            cameraAddr,
				ImportState:             true,
				ImportStateIdFunc:       cameraID(f, "tfacc-a"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password_wo_version", "keep_recordings_on_destroy"},
			},
			{
				// Every setting at once, renamed in place, with a new password.
				Config: cameraConfig(f, `  name                   = "tfacc-b"
  host                   = "192.0.2.11"
  port                   = 8443
  vendor                 = "HIKVISION"
  model                  = "DS-2CD2043G0-I"
  username               = "recorder"
  password_wo            = "second"
  password_wo_version    = 2
  rtsp_protocol          = "tcp"
  resolution             = "2560x1440"
  frame_rate             = 25
  bitrate_control        = "constant"
  constant_bitrate       = 2048
  recording_file_minutes = 10
  pre_record_seconds     = 10
  post_record_seconds    = 20
  keep_days              = 0
  keep_size_gb           = 20
  recording_mode         = "custom_1"
  custom_1_events        = ["motion", "intrusion", "enter", "digital_input"]
  custom_2_events        = []
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "https_enabled", "false"),
					resource.TestCheckResourceAttr(cameraAddr, "quality", "5"),
					resource.TestCheckResourceAttr(cameraAddr, "custom_1_events.#", "4"),
					resource.TestCheckResourceAttr(cameraAddr, "custom_2_events.#", "0"),
					cameraGone(f, "tfacc-a"),
					cameraIs(f, "tfacc-b", map[string]any{
						"camIP": "192.0.2.11", "camPort": 8443, "camUserName": "recorder", "connectionOverSSL": false, "camRtspProtocol": 2,
						"camResolution": "2560x1440", "camFps": 25, "camRecBitrateCtrl": 2, "camRecCbrBitrate": 2048, "camQuality": "5",
						"camRecTime": 10, "camPreRecTime": 10, "camPostRecTime": 20, "camIsRotByDate": false, "camIsRotBySpace": true,
						"camRotBySpace": 20, "custom1DetectArr": "[268435457 4096]", "custom1DIDetect": 1, "custom2DetectArr": "[0 0]",
						"custom2DIDetect": 0,
					}),
					func(*terraform.State) error {
						if !f.CameraPassword(id(), "second") {
							return fmt.Errorf("the camera does not hold the password sent with the new version")
						}

						return nil
					},
				),
			},
			{
				// Another model: what the configuration names is set again,
				// the rest takes the new model's defaults. The switch goes off.
				Config: cameraConfig(f, `  name                = "tfacc-b"
  host                = "192.0.2.11"
  port                = 8443
  vendor              = "D-Link"
  model               = "DCS-4602EV"
  username            = "recorder"
  password_wo         = "second"
  password_wo_version = 2
  rtsp_protocol       = "tcp"
  keep_days           = 45
  recording_mode      = "motion"
  custom_1_events     = ["motion", "intrusion", "enter", "digital_input"]
  enabled             = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "field_of_view", "4:3"),
					resource.TestCheckResourceAttr(cameraAddr, "resolution", "640x480"),
					resource.TestCheckResourceAttr(cameraAddr, "frame_rate", "15"),
					resource.TestCheckResourceAttr(cameraAddr, "bitrate_control", "variable"),
					resource.TestCheckResourceAttr(cameraAddr, "constant_bitrate", "1024"),
					resource.TestCheckResourceAttr(cameraAddr, "rtsp_protocol", "tcp"),
					resource.TestCheckResourceAttr(cameraAddr, "custom_1_events.#", "4"),
					resource.TestCheckResourceAttr(cameraAddr, "custom_2_events.#", "11"),
					resource.TestCheckResourceAttr(cameraAddr, "recording_file_minutes", "30"),
					resource.TestCheckResourceAttr(cameraAddr, "enabled", "false"),
					cameraIs(f, "tfacc-b", map[string]any{
						"camVendor": "D-Link", "camModel": "DCS-4602EV", "camRtspProtocol": 2, "camIsRotByDate": true, "camRotByDate": 45,
						"camIsRotBySpace": false, "enabled": false,
					}),
					func(*terraform.State) error {
						if !f.CameraPassword(id(), "second") {
							return fmt.Errorf("a change without a new password version sent a password")
						}

						return nil
					},
				),
			},
			{
				// Another field of view, with a resolution only it offers;
				// the frame rate is left to it.
				Config: cameraConfig(f, `  name                = "tfacc-b"
  host                = "192.0.2.11"
  port                = 8443
  vendor              = "D-Link"
  model               = "DCS-4602EV"
  username            = "recorder"
  password_wo         = "second"
  password_wo_version = 2
  rtsp_protocol       = "tcp"
  field_of_view       = "16:9"
  resolution          = "1280x720"
  keep_days           = 45
  recording_mode      = "motion"
  custom_1_events     = ["motion", "intrusion", "enter", "digital_input"]
  enabled             = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "field_of_view", "16:9"),
					resource.TestCheckResourceAttr(cameraAddr, "resolution", "1280x720"),
					resource.TestCheckResourceAttr(cameraAddr, "frame_rate", "15"),
					cameraIs(f, "tfacc-b", map[string]any{"camFov": "16:9", "camResolution": "1280x720", "camFps": 15, "camRtspProtocol": 2}),
				),
			},
			{
				// Back to the model's own field of view, by leaving both unset
				// is no change: what is unset keeps what the camera has.
				Config: cameraConfig(f, `  name                = "tfacc-b"
  host                = "192.0.2.11"
  port                = 8443
  vendor              = "D-Link"
  model               = "DCS-4602EV"
  username            = "recorder"
  password_wo         = "second"
  password_wo_version = 2
  rtsp_protocol       = "tcp"
  field_of_view       = "4:3"
  keep_days           = 45
  recording_mode      = "motion"
  custom_1_events     = ["motion", "intrusion", "enter", "digital_input"]
  enabled             = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "field_of_view", "4:3"),
					resource.TestCheckResourceAttr(cameraAddr, "resolution", "640x480"),
					cameraIs(f, "tfacc-b", map[string]any{"camFov": "4:3", "camResolution": "640x480"}),
				),
			},
		},
	})
}

func TestSurveillanceStationCameraNameTaken(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	other := f.AddCamera("tfacc-other", "D-Link", "DCS-4602EV")
	kept := f.AddCamera("tfacc-kept", "D-Link", "DCS-4602EV")
	f.KeepDeletedCamera(kept)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      cameraConfig(f, cameraBasic("tfacc-other", "")),
				ExpectError: wrapped("The provider never adopts an existing camera"),
			},
			{
				Config:      cameraConfig(f, cameraBasic("tfacc-kept", "")),
				ExpectError: wrapped("keeps a deleted camera named"),
			},
			{
				Config: cameraConfig(f, cameraBasic("tfacc-a", "")),
			},
			{
				Config:      cameraConfig(f, cameraBasic("tfacc-other", "")),
				ExpectError: wrapped("Camera name is taken"),
			},
			{
				// The refused rename changed nothing.
				Config: cameraConfig(f, cameraBasic("tfacc-a", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					cameraIs(f, "tfacc-a", map[string]any{"camIP": "192.0.2.10"}),
					func(*terraform.State) error {
						if ids := f.CameraIDs("tfacc-other"); len(ids) != 1 || ids[0] != other {
							return fmt.Errorf("cameras named tfacc-other = %v, want the one added", ids)
						}

						return nil
					},
				),
			},
		},
	})
}

func TestSurveillanceStationCameraRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for _, tc := range []struct {
		name, body, want string
	}{
		{"unknown model", `  name   = "tfacc-a"
  host   = "192.0.2.10"
  port   = 80
  vendor = "Example"
  model  = "Model-1"
`, "device pack does not have the vendor or model"},
		{"unknown field of view", cameraBasic("tfacc-a", `  field_of_view = "16:9"`), "a field of view the model does not have"},
		{"unknown event", cameraBasic("tfacc-a", `  custom_1_events = ["motion", "earthquake"]`), "is not an event of a custom recording mode"},
		{"unknown mode", cameraBasic("tfacc-a", `  recording_mode = "sometimes"`), "recording_mode"},
		{"version without password", cameraBasic("tfacc-a", `  password_wo_version = 1`), "password_wo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      cameraConfig(f, tc.body),
					ExpectError: wrapped(tc.want),
				}},
			})

			if ids := f.CameraIDs("tfacc-a"); len(ids) != 0 {
				t.Errorf("a refused camera was created: %v", ids)
			}
		})
	}
}

func TestSurveillanceStationCameraRefusedStream(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             cameraGone(f, "tfacc-a"),
		Steps: []resource.TestStep{
			{
				// The camera is created with the model's stream; the
				// resolution the model does not offer is refused after.
				Config:      cameraConfig(f, cameraBasic("tfacc-a", `  resolution = "1280x720"`)),
				ExpectError: wrapped("does not offer the resolution, frame rate or quality"),
			},
			{
				// Tainted: the next apply replaces it.
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  resolution = "2560x1440"`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "resolution", "2560x1440"),
					cameraIs(f, "tfacc-a", map[string]any{"camResolution": "2560x1440"}),
				),
			},
			{
				Config:      cameraConfig(f, cameraBasic("tfacc-a", `  resolution = "1280x720"`)),
				ExpectError: wrapped("does not offer the resolution, frame rate or quality"),
			},
			{
				// A refused update stored nothing.
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  resolution = "2560x1440"`)),
				Check:  cameraIs(f, "tfacc-a", map[string]any{"camResolution": "2560x1440"}),
			},
		},
	})
}

func TestSurveillanceStationCameraLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             cameraGone(f, "tfacc-a"),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.LoseReplyOnce(cameraSave) },
				Config:      cameraConfig(f, cameraBasic("tfacc-a", "")),
				ExpectError: wrapped("but the reply was lost"),
			},
			{
				// Tainted: the next apply replaces it.
				Config: cameraConfig(f, cameraBasic("tfacc-a", "")),
				Check: func(*terraform.State) error {
					if ids := f.CameraIDs("tfacc-a"); len(ids) != 1 {
						return fmt.Errorf("cameras named tfacc-a = %v, want one", ids)
					}

					return nil
				},
			},
		},
	})
}

func TestSurveillanceStationCameraChangedOutside(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	id := func() int64 { return f.CameraIDs("tfacc-a")[0] }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  keep_recordings_on_destroy = true`)),
			},
			{
				// Drift is put back.
				PreConfig: func() {
					f.ChangeCamera(id(), map[string]any{"camPort": 80, "camIsRotByDate": false, "enabled": false, "schedule": strings.Repeat("2", 336)})
				},
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  keep_recordings_on_destroy = true`)),
				Check: cameraIs(f, "tfacc-a", map[string]any{
					"camPort": 443, "camIsRotByDate": true, "enabled": true, "camSchedule": fmt.Sprint(week(1)),
				}),
			},
			{
				// A schedule that differs by time of day has no mode to show:
				// state reads it as one no configuration can name.
				PreConfig: func() {
					f.ChangeCamera(id(), map[string]any{"schedule": strings.Repeat("1", 300) + strings.Repeat("2", 36)})
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr(cameraAddr, "recording_mode", "mixed"),
			},
			{
				// The apply writes the configured mode for the whole week.
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  keep_recordings_on_destroy = true`)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(cameraAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "recording_mode", "continuous"),
					cameraIs(f, "tfacc-a", map[string]any{"camSchedule": fmt.Sprint(week(1))}),
				),
			},
			{
				// So does a mode the provider does not write, such as
				// advanced continuous recording.
				PreConfig:          func() { f.ChangeCamera(id(), map[string]any{"schedule": strings.Repeat("9", 336)}) },
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr(cameraAddr, "recording_mode", "other"),
			},
			{
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  keep_recordings_on_destroy = true
  recording_mode             = "motion"`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "recording_mode", "motion"),
					cameraIs(f, "tfacc-a", map[string]any{"camSchedule": fmt.Sprint(week(2))}),
				),
			},
			{
				// A camera deleted in Surveillance Station is created again.
				PreConfig: func() { f.RemoveCamera(id()) },
				Config:    cameraConfig(f, cameraBasic("tfacc-a", `  keep_recordings_on_destroy = true`)),
				Check:     cameraIs(f, "tfacc-a", map[string]any{"camPort": 443}),
			},
		},
		// Destroyed keeping its recordings, the camera stays, deleted.
		CheckDestroy: func(*terraform.State) error {
			ids := f.CameraIDs("tfacc-a")
			if len(ids) != 1 {
				return fmt.Errorf("cameras named tfacc-a after destroy = %v, want the deleted one", ids)
			}

			if cam := f.Camera(ids[0]); cam["deleted"] != true {
				return fmt.Errorf("the camera is not deleted with its recordings kept: %v", cam)
			}

			return nil
		},
	})
}

// Importing a camera takes it over as it is, and the apply after it would
// replace a schedule someone made by hand with one mode: the import of a
// camera whose schedule the provider does not write is refused, and neither
// name state has for one can be configured.
func TestSurveillanceStationCameraScheduleNotWritten(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	mixed := f.AddCamera("tfacc-mixed", "HIKVISION", "DS-2CD2043G0-I")
	other := f.AddCamera("tfacc-other", "HIKVISION", "DS-2CD2043G0-I")

	f.ChangeCamera(mixed, map[string]any{"schedule": strings.Repeat("1", 300) + strings.Repeat("2", 36)})
	f.ChangeCamera(other, map[string]any{"schedule": strings.Repeat("9", 336)})

	for name, tc := range map[string]struct {
		id   int64
		want string
	}{
		"tfacc-mixed": {mixed, "records in different modes at different times of the week"},
		"tfacc-other": {other, "records in the mode 9"},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:        cameraConfig(f, cameraBasic(name, "")),
				ResourceName:  cameraAddr,
				ImportState:   true,
				ImportStateId: strconv.FormatInt(tc.id, 10),
				ExpectError:   wrapped(tc.want),
			}},
		})
	}

	for _, mode := range []string{"mixed", "other"} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      cameraConfig(f, cameraBasic("tfacc-new", `  recording_mode = "`+mode+`"`)),
				PlanOnly:    true,
				ExpectError: wrapped("Invalid recording_mode"),
			}},
		})
	}

	if n := f.Calls(cameraSave); n != 0 {
		t.Fatalf("Save sent %d times, want none", n)
	}
}

// A configuration that ignores changes of recording_mode keeps a schedule
// made in Surveillance Station: the plan then holds what state read, which is
// no mode, and a change of anything else must not write a schedule for it.
func TestSurveillanceStationCameraKeepsIgnoredSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	id := func() int64 { return f.CameraIDs("tfacc-a")[0] }

	const ignored = `
  lifecycle {
    ignore_changes = [recording_mode]
  }`

	// Six days recorded all the time, and the last on motion from 06:00.
	byHand := week(1)
	for slot := 12; slot < 48; slot++ {
		byHand[6][slot] = 2
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             cameraGone(f, "tfacc-a"),
		Steps: []resource.TestStep{
			{
				Config: cameraConfig(f, cameraBasic("tfacc-a", ignored)),
			},
			{
				PreConfig: func() {
					f.ChangeCamera(id(), map[string]any{"schedule": strings.Repeat("1", 300) + strings.Repeat("2", 36)})
				},
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  keep_days = 45`+ignored)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "recording_mode", "mixed"),
					cameraIs(f, "tfacc-a", map[string]any{"camRotByDate": 45, "camSchedule": fmt.Sprint(byHand)}),
				),
			},
			{
				// No longer ignored, the configured mode is written.
				Config: cameraConfig(f, cameraBasic("tfacc-a", `  keep_days = 45`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cameraAddr, "recording_mode", "continuous"),
					cameraIs(f, "tfacc-a", map[string]any{"camRotByDate": 45, "camSchedule": fmt.Sprint(week(1))}),
				),
			},
		},
	})
}

// week is a schedule of seven days in one mode, as the fake answers it.
func week(mode int64) [][]int64 {
	out := make([][]int64, 7)

	for d := range out {
		out[d] = make([]int64, 48)
		for slot := range out[d] {
			out[d][slot] = mode
		}
	}

	return out
}

// Surveillance Station answers a read of a camera it has with its code for a
// missing privilege now and then: the read is sent again, a bounded number of
// times.
func TestSurveillanceStationCameraReadRetried(t *testing.T) {
	t.Parallel()

	const getInfo = "SYNO.SurveillanceStation.Camera.GetInfo"

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: cameraConfig(f, cameraBasic("tfacc-a", "")),
			},
			{
				// One refused read is tried again, and the change goes through.
				PreConfig: func() { f.FailOnce(getInfo, 105) },
				Config:    cameraConfig(f, cameraBasic("tfacc-a", `  keep_days = 45`)),
				Check:     cameraIs(f, "tfacc-a", map[string]any{"camRotByDate": 45}),
			},
			{
				// A read refused every time, the last one also in a fresh
				// session, is reported.
				PreConfig: func() {
					for range 5 {
						f.FailOnce(getInfo, 105)
					}
				},
				Config:      cameraConfig(f, cameraBasic("tfacc-a", `  keep_days = 60`)),
				ExpectError: wrapped("refused the session"),
			},
		},
	})
}

package surveillancestation_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmsurveillancestation "github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccSurveillanceStationCamera creates, changes and destroys one tfacc- camera on
// a documentation address, which no camera answers on. It is a plain write
// test: it changes no setting. It needs a free camera licence.
func TestAccSurveillanceStationCamera(t *testing.T) {
	c, token := acctest.Setup(t, acctest.SurveillanceStationCameras)
	acctest.PreCheckCameraLicense(t, c)

	name, renamed := acctest.Prefix+token+"-a", acctest.Prefix+token+"-a2"

	const addr = "synology_surveillancestation_camera.test"

	config := func(body string) string {
		return acctest.LiveConfig("\nresource \"synology_surveillancestation_camera\" \"test\" {\n" + body + "\n}\n")
	}

	var id int64

	live := func(n string, check func(dsmsurveillancestation.Camera) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			cameras, err := dsmsurveillancestation.CamerasNamed(context.Background(), c, n)
			if err != nil || len(cameras) != 1 {
				return fmt.Errorf("cameras named %s: %d, %v", n, len(cameras), err)
			}

			if id == 0 {
				id = cameras[0].ID
			}

			if cameras[0].ID != id {
				return fmt.Errorf("the camera named %s has id %d, not %d: it was replaced, not changed in place", n, cameras[0].ID, id)
			}

			got, found, err := dsmsurveillancestation.GetCamera(context.Background(), c, id)
			if err != nil || !found {
				return fmt.Errorf("camera %d: %v, %v", id, found, err)
			}

			return check(got)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy:             acctest.CheckGone(c, acctest.SurveillanceStationCameras, name, renamed),
		Steps: []resource.TestStep{
			{
				Config: config(`  name                = "` + name + `"
  host                = "192.0.2.10"
  port                = 443
  vendor              = "HIKVISION"
  model               = "DS-2CD2043G0-I"
  username            = "tfacc"
  password_wo         = "` + acctest.Prefix + token + `"
  password_wo_version = 1
  https_enabled       = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					live(name, func(got dsmsurveillancestation.Camera) error {
						if got.Host != "192.0.2.10" || got.Port != 443 || !got.HTTPS || got.Username != "tfacc" || !got.Enabled || got.Deleted ||
							got.KeepDays != 30 || got.KeepSizeGB != 0 || !got.Uniform || got.Mode != dsmsurveillancestation.ModeContinuous {
							return fmt.Errorf("the camera = %+v", got)
						}

						return nil
					}),
					resource.TestCheckResourceAttr(addr, "channel", "1"),
					resource.TestCheckResourceAttr(addr, "rtsp_protocol", "auto_tcp"),
					resource.TestCheckResourceAttr(addr, "bitrate_control", "variable"),
					resource.TestCheckResourceAttrSet(addr, "resolution"),
					resource.TestCheckResourceAttrSet(addr, "frame_rate"),
					resource.TestCheckResourceAttr(addr, "recording_mode", "continuous"),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return fmt.Sprint(id), nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password_wo_version", "keep_recordings_on_destroy"},
			},
			{
				// Every setting at once, renamed in place.
				Config: config(`  name                   = "` + renamed + `"
  host                   = "192.0.2.11"
  port                   = 8443
  vendor                 = "HIKVISION"
  model                  = "DS-2CD2043G0-I"
  username               = "tfacc2"
  password_wo            = "` + acctest.Prefix + token + `-2"
  password_wo_version    = 2
  rtsp_protocol          = "auto_udp"
  resolution             = "2560x1440"
  bitrate_control        = "constant"
  constant_bitrate       = 2048
  recording_file_minutes = 10
  pre_record_seconds     = 30
  post_record_seconds    = 30
  keep_days              = 0
  keep_size_gb           = 20
  recording_mode         = "custom_1"
  custom_1_events        = ["motion", "tampering", "audio", "intrusion", "face", "unattended_object", "missing_object", "enter", "exit"]
  custom_2_events        = []
  enabled                = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					live(renamed, func(got dsmsurveillancestation.Camera) error {
						custom1, ok := got.Custom1.Names()
						if got.Host != "192.0.2.11" || got.Port != 8443 || got.HTTPS || got.Username != "tfacc2" || got.Enabled ||
							got.RTSPProtocol != dsmsurveillancestation.RTSPProtocols["auto_udp"] || got.Resolution != "2560x1440" ||
							got.BitrateControl != dsmsurveillancestation.BitrateControls["constant"] || got.ConstantBitrate != 2048 ||
							got.RecordMinutes != 10 || got.PreRecordSeconds != 30 || got.PostRecordSeconds != 30 ||
							got.KeepDays != 0 || got.KeepSizeGB != 20 || !got.Uniform || got.Mode != dsmsurveillancestation.ModeCustom1 ||
							!ok || len(custom1) != 9 || got.Custom2 != (dsmsurveillancestation.Triggers{}) {
							return fmt.Errorf("the camera = %+v (custom 1 %v)", got, custom1)
						}

						return nil
					}),
					resource.TestCheckResourceAttr(addr, "custom_1_events.#", "9"),
					resource.TestCheckResourceAttr(addr, "custom_2_events.#", "0"),
				),
			},
			{
				// Another model, in place: what the configuration names is
				// set again, the rest takes the new model's defaults.
				Config: config(`  name                = "` + renamed + `"
  host                = "192.0.2.11"
  port                = 8443
  vendor              = "D-Link"
  model               = "DCS-4602EV"
  username            = "tfacc2"
  password_wo         = "` + acctest.Prefix + token + `-2"
  password_wo_version = 2
  rtsp_protocol       = "auto_udp"
  recording_mode      = "motion"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					live(renamed, func(got dsmsurveillancestation.Camera) error {
						if got.Vendor != "D-Link" || got.Model != "DCS-4602EV" || got.RTSPProtocol != dsmsurveillancestation.RTSPProtocols["auto_udp"] ||
							!got.Enabled || got.KeepDays != 30 || got.KeepSizeGB != 0 || got.Mode != dsmsurveillancestation.ModeMotion || got.RecordMinutes != 30 {
							return fmt.Errorf("the camera = %+v", got)
						}

						return nil
					}),
					resource.TestCheckResourceAttr(addr, "bitrate_control", "variable"),
					resource.TestCheckResourceAttr(addr, "field_of_view", "4:3"),
					resource.TestCheckResourceAttr(addr, "enabled", "true"),
				),
			},
			{
				// Another field of view, with a stream only it offers.
				Config: config(`  name                = "` + renamed + `"
  host                = "192.0.2.11"
  port                = 8443
  vendor              = "D-Link"
  model               = "DCS-4602EV"
  username            = "tfacc2"
  password_wo         = "` + acctest.Prefix + token + `-2"
  password_wo_version = 2
  rtsp_protocol       = "auto_udp"
  field_of_view       = "16:9"
  resolution          = "1280x720"
  frame_rate          = 30
  recording_mode      = "motion"
`),
				Check: live(renamed, func(got dsmsurveillancestation.Camera) error {
					if got.FieldOfView != "16:9" || got.Resolution != "1280x720" || got.FPS != 30 {
						return fmt.Errorf("the camera = %+v", got)
					}

					return nil
				}),
			},
		},
	})
}

// TestAccSurveillanceStationTimeLapseTask creates, changes and destroys one
// tfacc- time lapse task of a tfacc- camera on a documentation address, which
// records nothing, so the task makes no video. It is a plain write test: it
// changes no setting. It needs a free camera licence.
func TestAccSurveillanceStationTimeLapseTask(t *testing.T) {
	c, token := acctest.Setup(t, acctest.SurveillanceStationCameras)
	acctest.PreCheckCameraLicense(t, c)

	camera, name, renamed := acctest.Prefix+token+"-cam", acctest.Prefix+token+"-a", acctest.Prefix+token+"-a2"

	const addr = "synology_surveillancestation_time_lapse_task.test"

	config := func(body string) string {
		return acctest.LiveConfig(`
resource "synology_surveillancestation_camera" "test" {
  name   = "` + camera + `"
  host   = "192.0.2.14"
  port   = 443
  vendor = "HIKVISION"
  model  = "DS-2CD2043G0-I"
}

resource "synology_surveillancestation_time_lapse_task" "test" {
  camera_id = synology_surveillancestation_camera.test.id
` + body + `
}
`)
	}

	var id int64

	live := func(n string, check func(dsmsurveillancestation.TimeLapse) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			tasks, err := dsmsurveillancestation.TimeLapsesNamed(context.Background(), c, n)
			if err != nil || len(tasks) != 1 {
				return fmt.Errorf("time lapse tasks named %s: %d, %v", n, len(tasks), err)
			}

			if id == 0 {
				id = tasks[0].ID
			}

			if tasks[0].ID != id {
				return fmt.Errorf("the task named %s has id %d, not %d: it was replaced, not changed in place", n, tasks[0].ID, id)
			}

			return check(tasks[0])
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			acctest.CheckGone(c, acctest.SurveillanceStationTimeLapses, name, renamed),
			acctest.CheckGone(c, acctest.SurveillanceStationCameras, camera),
		),
		Steps: []resource.TestStep{
			{
				// Without a limit by days, which a create cannot turn off.
				Config: config(`  name             = "` + name + `"
  compression_rate = 240
  keep_days        = 0
  keep_size_gb     = 15
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					live(name, func(got dsmsurveillancestation.TimeLapse) error {
						if !got.Enabled || got.Deleted || !got.Scheduled || !got.AllWeek || got.CompressionRate != 240 ||
							got.FrameRate != dsmsurveillancestation.TimeLapseFrameRates["high"] || got.FileMinutes != 6 || got.EventRate != nil ||
							len(got.Events) != 0 || got.KeepDays != 0 || got.KeepSizeGB != 15 {
							return fmt.Errorf("the task = %+v", got)
						}

						return nil
					}),
					resource.TestCheckResourceAttr(addr, "frame_rate", "high"),
					resource.TestCheckNoResourceAttr(addr, "event_rate"),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return fmt.Sprint(id), nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"keep_recordings_on_destroy"},
			},
			{
				// Every setting at once, renamed in place and turned off.
				Config: config(`  name             = "` + renamed + `"
  enabled          = false
  compression_rate = 600
  frame_rate       = "best"
  file_minutes     = 10
  event_rate       = 1
  events           = ["motion", "audio", "tampering", "digital_input", "intrusion", "face", "enter", "exit"]
  keep_days        = 30
`),
				Check: live(renamed, func(got dsmsurveillancestation.TimeLapse) error {
					if got.Enabled || got.CompressionRate != 600 || got.FrameRate != dsmsurveillancestation.TimeLapseFrameRates["best"] ||
						got.FileMinutes != 10 || got.EventRate == nil || *got.EventRate != dsmsurveillancestation.TimeLapseOriginalSpeed ||
						len(got.Events) != 8 || got.KeepDays != 30 || got.KeepSizeGB != 0 {
						return fmt.Errorf("the task = %+v", got)
					}

					return nil
				}),
			},
			{
				// A rate of its own while an event lasts.
				Config: config(`  name             = "` + renamed + `"
  compression_rate = 600
  event_rate       = 120
  events           = ["motion"]
`),
				Check: live(renamed, func(got dsmsurveillancestation.TimeLapse) error {
					if !got.Enabled || got.EventRate == nil || *got.EventRate != 120 || len(got.Events) != 1 || got.KeepDays != 180 ||
						got.FrameRate != dsmsurveillancestation.TimeLapseFrameRates["high"] || got.FileMinutes != 6 {
						return fmt.Errorf("the task = %+v", got)
					}

					return nil
				}),
			},
		},
	})
}

// TestAccSurveillanceStationNotificationFilters changes which events send a
// push notification, so it is a settings test; the filters are put back when
// it ends. It needs no camera and no licence, and sends no notification: no
// event occurs.
func TestAccSurveillanceStationNotificationFilters(t *testing.T) {
	acctest.PreCheckSettings(t)

	c := acctest.Client(t)

	filters := func(ctx context.Context) (map[string]int64, error) {
		list, err := dsmsurveillancestation.NotificationFilters(ctx, c)
		out := map[string]int64{}

		for _, f := range list {
			out[f.Event] = f.Channels
		}

		return out, err
	}

	acctest.SettingsSnapshot(t, filters, func(ctx context.Context, before map[string]int64) error {
		byType := map[int64]int64{}

		for event, channels := range before {
			if kind, ok := dsmsurveillancestation.NotificationEventType(event); ok {
				byType[kind] = channels
			}
		}

		return dsmsurveillancestation.SetNotificationFilters(ctx, c, byType)
	})

	before, err := filters(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	const addr = "synology_surveillancestation_notification_filters.test"

	push := dsmsurveillancestation.NotificationChannels["push"]

	// pushOn checks that exactly the events named send a push, and that no
	// other way of notifying changed.
	pushOn := func(events ...string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			now, err := filters(context.Background())
			if err != nil {
				return err
			}

			for event, channels := range now {
				want := before[event] &^ push
				for _, named := range events {
					if named == event {
						want |= push
					}
				}

				if channels != want {
					return fmt.Errorf("the event %s notifies as %d, want %d", event, channels, want)
				}
			}

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(`
resource "synology_surveillancestation_notification_filters" "test" {
  push_events = ["camera_connect_lost", "camera_connect_resumed"]
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					pushOn("camera_connect_lost", "camera_connect_resumed"),
					resource.TestCheckResourceAttr(addr, "push_events.#", "2"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "notification_filters",
				ImportStateVerify: true,
			},
			{
				Config: acctest.LiveConfig(`
resource "synology_surveillancestation_notification_filters" "test" {
  push_events = ["camera_connect_lost", "motion_detection", "device_added"]
}
`),
				Check: pushOn("camera_connect_lost", "motion_detection", "device_added"),
			},
		},
	})
}

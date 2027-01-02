package surveillancestation_test

import (
	"fmt"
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
	timeLapseAddr = "synology_surveillancestation_time_lapse_task.test"
	timeLapseSave = "SYNO.SurveillanceStation.TimeLapse.SaveTask"
)

// timeLapseConfig is a time lapse task of the camera cameraID with the given
// body lines.
func timeLapseConfig(f *dsmfake.Fake, cameraID int64, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_surveillancestation_time_lapse_task\" \"test\" {\n  camera_id = "+
		strconv.FormatInt(cameraID, 10)+"\n"+body+"\n}\n")
}

func timeLapseGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if ids := f.TimeLapseIDs(name); len(ids) != 0 {
			return fmt.Errorf("time lapse tasks named %s are still there: %v", name, ids)
		}

		return nil
	}
}

// timeLapseIs checks the one task named name as the fake holds it.
func timeLapseIs(f *dsmfake.Fake, name string, want map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ids := f.TimeLapseIDs(name)
		if len(ids) != 1 {
			return fmt.Errorf("%d time lapse tasks named %s", len(ids), name)
		}

		task := f.TimeLapse(ids[0])

		for k, v := range want {
			if fmt.Sprint(task[k]) != fmt.Sprint(v) {
				return fmt.Errorf("%s = %v, want %v (%v)", k, task[k], v, task)
			}
		}

		return nil
	}
}

func timeLapseID(f *dsmfake.Fake, name string) func(*terraform.State) (string, error) {
	return func(*terraform.State) (string, error) {
		ids := f.TimeLapseIDs(name)
		if len(ids) != 1 {
			return "", fmt.Errorf("%d time lapse tasks named %s", len(ids), name)
		}

		return strconv.FormatInt(ids[0], 10), nil
	}
}

func TestSurveillanceStationTimeLapseTaskLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	camera := f.AddCamera("tfacc-cam", "HIKVISION", "DS-2CD2043G0-I")
	other := f.AddCamera("tfacc-cam2", "D-Link", "DCS-4602EV")

	var first string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.CheckedEnv(t, f)),
		CheckDestroy:             timeLapseGone(f, "tfacc-b"),
		Steps: []resource.TestStep{
			{
				// Without a limit by days, which a create cannot turn off:
				// the task is changed right after.
				Config: timeLapseConfig(f, camera, `  name             = "tfacc-a"
  compression_rate = 240
  keep_days        = 0
  keep_size_gb     = 15
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(timeLapseAddr, "id"),
					resource.TestCheckResourceAttr(timeLapseAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(timeLapseAddr, "frame_rate", "high"),
					resource.TestCheckResourceAttr(timeLapseAddr, "file_minutes", "6"),
					resource.TestCheckResourceAttr(timeLapseAddr, "events.#", "0"),
					resource.TestCheckResourceAttr(timeLapseAddr, "keep_days", "0"),
					resource.TestCheckResourceAttr(timeLapseAddr, "keep_recordings_on_destroy", "false"),
					resource.TestCheckNoResourceAttr(timeLapseAddr, "event_rate"),
					timeLapseIs(f, "tfacc-a", map[string]any{
						"cameraId": camera, "cameraName": "tfacc-cam", "type": 2, "schedule": strings.Repeat("1", 336), "enabled": true,
						"compressFactor": 240, "videoSmooth": 2, "trucateMinute": 6, "blReduceTimeFactor": false, "detectMode": "",
						"blLimitByDate": false, "blLimitBySize": true, "sizeLimitGB": 15, "blRotateFile": true,
					}),
					func(s *terraform.State) error {
						first = s.RootModule().Resources[timeLapseAddr].Primary.ID
						return nil
					},
				),
			},
			{
				ResourceName:            timeLapseAddr,
				ImportState:             true,
				ImportStateIdFunc:       timeLapseID(f, "tfacc-a"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"keep_recordings_on_destroy"},
			},
			{
				// Every setting at once, renamed in place and turned off.
				Config: timeLapseConfig(f, camera, `  name             = "tfacc-b"
  enabled          = false
  compression_rate = 600
  frame_rate       = "per_second"
  file_minutes     = 10
  event_rate       = 1
  events           = ["motion", "intrusion", "enter", "digital_input"]
  keep_days        = 30
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(timeLapseAddr, "keep_size_gb", "0"),
					resource.TestCheckResourceAttr(timeLapseAddr, "events.#", "4"),
					timeLapseGone(f, "tfacc-a"),
					timeLapseIs(f, "tfacc-b", map[string]any{
						"enabled": false, "compressFactor": 600, "videoSmooth": 4, "trucateMinute": 10, "blReduceTimeFactor": true,
						"reducedCompType": 1, "detectMode": "8,12,43,61", "blLimitByDate": true, "dayLimit": 30, "blLimitBySize": false,
					}),
					func(s *terraform.State) error {
						if id := s.RootModule().Resources[timeLapseAddr].Primary.ID; id != first {
							return fmt.Errorf("the task has id %s, not %s: it was replaced, not changed in place", id, first)
						}

						return nil
					},
				),
			},
			{
				// A rate of its own while an event lasts.
				Config: timeLapseConfig(f, camera, `  name             = "tfacc-b"
  enabled          = false
  compression_rate = 600
  frame_rate       = "per_second"
  file_minutes     = 10
  event_rate       = 120
  events           = ["motion"]
  keep_days        = 30
`),
				Check: timeLapseIs(f, "tfacc-b", map[string]any{
					"blReduceTimeFactor": true, "reducedCompType": 0, "reducedCompressFactor": 120, "detectMode": "8",
				}),
			},
			{
				// Surveillance Station cannot change a task's camera: the
				// task is replaced.
				Config: timeLapseConfig(f, other, `  name             = "tfacc-b"
  compression_rate = 600
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					timeLapseIs(f, "tfacc-b", map[string]any{"cameraId": other, "cameraName": "tfacc-cam2", "blReduceTimeFactor": false, "dayLimit": 180}),
					func(s *terraform.State) error {
						if id := s.RootModule().Resources[timeLapseAddr].Primary.ID; id == first {
							return fmt.Errorf("the task kept its id %s across a change of camera", id)
						}

						return nil
					},
				),
			},
		},
	})
}

func TestSurveillanceStationTimeLapseTaskRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	camera := f.AddCamera("tfacc-cam", "HIKVISION", "DS-2CD2043G0-I")
	kept := f.AddCamera("tfacc-kept-cam", "D-Link", "DCS-4602EV")
	f.KeepDeletedCamera(kept)
	f.AddTimeLapse("tfacc-other", camera)
	f.KeepDeletedTimeLapse(f.AddTimeLapse("tfacc-kept", camera))

	basic := func(name string) string { return "  name             = \"" + name + "\"\n  compression_rate = 240\n" }

	for _, tc := range []struct {
		name, config, want string
	}{
		{"taken name", timeLapseConfig(f, camera, basic("tfacc-other")), "The provider never adopts an existing task"},
		{"name of a deleted task", timeLapseConfig(f, camera, basic("tfacc-kept")), "keeps a deleted time lapse task named"},
		{"no camera", timeLapseConfig(f, 4711, basic("tfacc-a")), "Camera not found"},
		{"deleted camera", timeLapseConfig(f, kept, basic("tfacc-a")), "Camera not found"},
		{"unknown event", timeLapseConfig(f, camera, basic("tfacc-a")+`  events = ["motion", "earthquake"]`), "is not an event of a time lapse task"},
		{"unknown frame rate", timeLapseConfig(f, camera, basic("tfacc-a")+`  frame_rate = "cinematic"`), "frame_rate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      tc.config,
					ExpectError: wrapped(tc.want),
				}},
			})

			if ids := f.TimeLapseIDs("tfacc-a"); len(ids) != 0 {
				t.Errorf("a refused task was created: %v", ids)
			}
		})
	}
}

func TestSurveillanceStationTimeLapseTaskLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	camera := f.AddCamera("tfacc-cam", "HIKVISION", "DS-2CD2043G0-I")

	config := timeLapseConfig(f, camera, "  name             = \"tfacc-a\"\n  compression_rate = 240\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             timeLapseGone(f, "tfacc-a"),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.LoseReplyOnce(timeLapseSave) },
				Config:      config,
				ExpectError: wrapped("but the reply was lost"),
			},
			{
				// Tainted: the next apply replaces it.
				Config: config,
				Check: func(*terraform.State) error {
					if ids := f.TimeLapseIDs("tfacc-a"); len(ids) != 1 {
						return fmt.Errorf("time lapse tasks named tfacc-a = %v, want one", ids)
					}

					return nil
				},
			},
		},
	})
}

// Importing a task takes it over as it is, and the apply after it would make
// a task that runs part of the week run all week: the import is refused, and
// no configuration can ask for part of the week.
func TestSurveillanceStationTimeLapseTaskPartWeekNotWritten(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	camera := f.AddCamera("tfacc-cam", "HIKVISION", "DS-2CD2043G0-I")
	task := f.AddTimeLapse("tfacc-part", camera)

	f.ChangeTimeLapse(task, map[string]any{"schedule": strings.Repeat("0", 48) + strings.Repeat("1", 288)})

	body := func(name, more string) string {
		return `  name             = "` + name + `"
  compression_rate = 240
` + more
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:        timeLapseConfig(f, camera, body("tfacc-part", "")),
			ResourceName:  timeLapseAddr,
			ImportState:   true,
			ImportStateId: strconv.FormatInt(task, 10),
			ExpectError:   wrapped("runs only part of the week"),
		}},
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      timeLapseConfig(f, camera, body("tfacc-new", `  schedule_mode = "part_week"`)),
			PlanOnly:    true,
			ExpectError: wrapped("Invalid schedule_mode"),
		}},
	})

	if n := f.Calls(timeLapseSave); n != 0 {
		t.Fatalf("SaveTask sent %d times, want none", n)
	}
}

// A configuration that ignores changes of schedule_mode keeps the half hours
// a task was given in Surveillance Station: the plan then holds what state
// read, and a change of anything else must leave the schedule alone.
func TestSurveillanceStationTimeLapseTaskKeepsIgnoredSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	camera := f.AddCamera("tfacc-cam", "HIKVISION", "DS-2CD2043G0-I")

	id := func() int64 { return f.TimeLapseIDs("tfacc-a")[0] }

	const ignored = `
  lifecycle {
    ignore_changes = [schedule_mode]
  }`

	byHand := strings.Repeat("0", 48) + strings.Repeat("1", 288)

	config := func(rate, more string) string {
		return timeLapseConfig(f, camera, `  name             = "tfacc-a"
  compression_rate = `+rate+more)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             timeLapseGone(f, "tfacc-a"),
		Steps: []resource.TestStep{
			{
				Config: config("240", ignored),
				Check:  resource.TestCheckResourceAttr(timeLapseAddr, "schedule_mode", "all_week"),
			},
			{
				PreConfig: func() { f.ChangeTimeLapse(id(), map[string]any{"schedule": byHand}) },
				Config:    config("480", ignored),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(timeLapseAddr, "schedule_mode", "part_week"),
					timeLapseIs(f, "tfacc-a", map[string]any{"compressFactor": 480, "schedule": byHand}),
				),
			},
			{
				// No longer ignored, the task runs all week again.
				Config: config("480", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(timeLapseAddr, "schedule_mode", "all_week"),
					timeLapseIs(f, "tfacc-a", map[string]any{"compressFactor": 480, "schedule": strings.Repeat("1", 336)}),
				),
			},
		},
	})
}

func TestSurveillanceStationTimeLapseTaskChangedOutside(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	camera := f.AddCamera("tfacc-cam", "HIKVISION", "DS-2CD2043G0-I")

	id := func() int64 { return f.TimeLapseIDs("tfacc-a")[0] }

	config := timeLapseConfig(f, camera, `  name                       = "tfacc-a"
  compression_rate           = 240
  keep_recordings_on_destroy = true
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Drift is put back.
				PreConfig: func() {
					f.ChangeTimeLapse(id(), map[string]any{"compressFactor": 90, "enabled": false, "blLimitByDate": false, "detectMode": "8,9"})
				},
				Config: config,
				Check: timeLapseIs(f, "tfacc-a", map[string]any{
					"compressFactor": 240, "enabled": true, "blLimitByDate": true, "dayLimit": 180, "detectMode": "",
				}),
			},
			{
				// A task that runs only part of the week is one no
				// configuration can describe: state reads it as such.
				PreConfig: func() {
					f.ChangeTimeLapse(id(), map[string]any{"schedule": strings.Repeat("0", 48) + strings.Repeat("1", 288)})
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr(timeLapseAddr, "schedule_mode", "part_week"),
			},
			{
				// The apply makes it run all week again.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(timeLapseAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(timeLapseAddr, "schedule_mode", "all_week"),
					timeLapseIs(f, "tfacc-a", map[string]any{"schedule": strings.Repeat("1", 336)}),
				),
			},
			{
				// A task that makes one video of a time range is not managed.
				PreConfig: func() {
					f.ChangeTimeLapse(id(), map[string]any{"schedule": strings.Repeat("1", 336), "type": 1})
				},
				Config:      config,
				ExpectError: wrapped("makes one video of a time range"),
			},
			{
				// A task deleted in Surveillance Station is created again.
				PreConfig: func() { f.RemoveTimeLapse(id()) },
				Config:    config,
				Check:     timeLapseIs(f, "tfacc-a", map[string]any{"compressFactor": 240, "type": 2}),
			},
		},
		// Destroyed keeping its videos, the task stays, deleted.
		CheckDestroy: func(*terraform.State) error {
			ids := f.TimeLapseIDs("tfacc-a")
			if len(ids) != 1 {
				return fmt.Errorf("time lapse tasks named tfacc-a after destroy = %v, want the deleted one", ids)
			}

			if task := f.TimeLapse(ids[0]); task["deleted"] != true {
				return fmt.Errorf("the task is not deleted with its videos kept: %v", task)
			}

			return nil
		},
	})
}

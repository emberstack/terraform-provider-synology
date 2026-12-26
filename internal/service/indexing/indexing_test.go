package indexing_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const schedulerAPI = "SYNO.Core.MediaIndexing.Scheduler"

func TestMediaIndexing(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "synology_media_indexing" "test" {
  thumbnail_quality   = "high"
  schedule_mode       = "schedule"
  schedule_days       = [0, 6]
  schedule_start_hour = 2
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_media_indexing.test", "schedule_hours", "1"),
					func(*terraform.State) error {
						s := f.Settings(schedulerAPI)
						if fmt.Sprint(s["week"]) != "[true false false false false false true]" || fmt.Sprint(s["start"]) != "map[hour:2]" || s["mode"] != "schedule" {
							return fmt.Errorf("DSM's schedule is %v", s)
						}

						if q := f.Settings("SYNO.Core.MediaIndexing.ThumbnailQuality")["thumbnail_quality"]; q != "high" {
							return fmt.Errorf("DSM's thumbnail quality is %v", q)
						}

						// The schedule travels whole.
						if keys := f.LastKeys(schedulerAPI + ".set"); !slices.Equal(keys, []string{"duration", "mode", "start", "week"}) {
							return fmt.Errorf("the schedule set sent %v", keys)
						}

						return nil
					},
				),
			},
			{
				// Back to always: only the mode is sent.
				Config: acctest.FakeConfig(f, `resource "synology_media_indexing" "test" { schedule_mode = "always" }`),
				Check: func(*terraform.State) error {
					if keys := f.LastKeys(schedulerAPI + ".set"); !slices.Equal(keys, []string{"mode"}) {
						return fmt.Errorf("the schedule set sent %v", keys)
					}

					return nil
				},
			},
			{ResourceName: "synology_media_indexing.test", ImportState: true, ImportStateId: "media_indexing", ImportStateVerify: true},
			{ResourceName: "synology_media_indexing.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

func TestMediaIndexingValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for body, want := range map[string]string{
		`thumbnail_quality = "best"`: `thumbnail_quality must be one of "normal", "high"; got "best"`,
		`schedule_days = [7]`:        `days from 0 \(Sunday\) to 6`,
		`schedule_hours = 0`:         `schedule_hours must be between 1 and 24; got 0`,
		`schedule_start_hour = 24`:   `schedule_start_hour must be between 0 and 23; got 24`,
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      acctest.FakeConfig(f, "resource \"synology_media_indexing\" \"test\" {\n  "+body+"\n}\n"),
				ExpectError: regexp.MustCompile(want),
			}},
		})
	}
}

func foldersConfig(f *dsmfake.Fake, music bool) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_media_indexing_folders" "test" {
  folders = [{
    path  = "/media/photos"
    name  = "photos"
    photo = true
    music = %t
    video = false
  }]
}
`, music))
}

func TestMediaIndexingFolders(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/photo", "photo", true, "photo", "video")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves the folders indexed.
		CheckDestroy: func(*terraform.State) error {
			if got := f.MediaFolders(); !slices.Equal(got, []string{"/photo", "/media/photos"}) {
				return fmt.Errorf("after destroy DSM indexes %v", got)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: foldersConfig(f, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_media_indexing_folders.test", "folders.#", "1"),
					// The default folder stays and is not shown.
					func(*terraform.State) error {
						if got := f.MediaFolders(); !slices.Equal(got, []string{"/photo", "/media/photos"}) {
							return fmt.Errorf("DSM indexes %v", got)
						}

						return nil
					},
				),
			},
			{
				Config: foldersConfig(f, true),
				Check:  resource.TestCheckTypeSetElemNestedAttrs("synology_media_indexing_folders.test", "folders.*", map[string]string{"music": "true"}),
			},
			{ResourceName: "synology_media_indexing_folders.test", ImportState: true, ImportStateId: "media_indexing_folders", ImportStateVerify: true},
			{ResourceName: "synology_media_indexing_folders.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

func TestMediaIndexingFoldersRefusals(t *testing.T) {
	t.Parallel()

	// Folders DSM indexes that the configuration leaves out are never
	// dropped by a create.
	f := dsmfake.New(t)
	f.AddMediaFolder("/media/old", "old", false, "music")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps:                    []resource.TestStep{{Config: foldersConfig(f, false), ExpectError: regexp.MustCompile(`DSM indexes /media/old`)}},
	})

	// A change in DSM before the plan shows in the plan, which removes the
	// folder; TestMediaIndexingFoldersChangedAfterPlan covers a change after
	// it.
	g := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(g),
		Steps: []resource.TestStep{
			{Config: foldersConfig(g, false)},
			{
				PreConfig: func() { g.AddMediaFolder("/media/new", "new", false, "video") },
				Config:    foldersConfig(g, true),
				// The refresh shows the new folder, so the plan removes it.
				Check: func(*terraform.State) error {
					if got := g.MediaFolders(); !slices.Equal(got, []string{"/media/photos"}) {
						return fmt.Errorf("DSM indexes %v", got)
					}

					return nil
				},
			},
		},
	})
}

// In always mode the write carries the mode alone, so a changed schedule is
// refused instead of waiting for days that never show, and one that matches
// what DSM keeps applies.
func TestMediaIndexingScheduleInAlwaysMode(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(schedulerAPI, "duration", 5.0)

	refused := func(name string) *regexp.Regexp {
		return regexp.MustCompile(`DSM\s+indexes\s+always,\s+and\s+the\s+provider\s+changes\s+` + name + `\s+only\s+in\s+schedule\s+mode`)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      acctest.FakeConfig(f, `resource "synology_media_indexing" "test" { schedule_days = [1, 2] }`),
				ExpectError: refused("schedule_days"),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_media_indexing" "test" {
  schedule_mode  = "always"
  schedule_hours = 2
}
`),
				ExpectError: refused("schedule_hours"),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_media_indexing" "test" {
  schedule_mode  = "always"
  schedule_hours = 5
}
`),
				Check: resource.TestCheckResourceAttr("synology_media_indexing.test", "schedule_hours", "5"),
			},
		},
	})

	if n := f.Calls(schedulerAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; no step has a schedule to write", n)
	}
}

// A schedule DSM reports only in part cannot be sent back whole.
func TestMediaIndexingIncompleteSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(schedulerAPI, "week", nil)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `resource "synology_media_indexing" "test" { thumbnail_quality = "high" }`),
				Check:  resource.TestCheckNoResourceAttr("synology_media_indexing.test", "schedule_days.#"),
			},
			{
				Config:      acctest.FakeConfig(f, `resource "synology_media_indexing" "test" { schedule_mode = "schedule" }`),
				ExpectError: regexp.MustCompile(`DSM\s+does\s+not\s+report\s+its\s+whole\s+indexing\s+schedule`),
			},
		},
	})

	if n := f.Calls(schedulerAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a partial schedule must never be sent", n)
	}
}

// An empty set of days reads back as an empty set, not null.
func TestMediaIndexingNoDays(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_media_indexing" "test" {
  schedule_mode = "schedule"
  schedule_days = []
}
`),
			Check: resource.TestCheckResourceAttr("synology_media_indexing.test", "schedule_days.#", "0"),
		}},
	})
}

// folders, or one folder's path, computed from another resource: validation
// skips what it cannot know yet.
func TestMediaIndexingFoldersUnknownAtValidate(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"path": `
resource "terraform_data" "source" {
  input = "/media/photos"
}

resource "synology_media_indexing_folders" "test" {
  folders = [{
    path  = terraform_data.source.output
    name  = "photos"
    photo = true
    music = false
    video = false
  }]
}
`,
		"folders": `
resource "terraform_data" "source" {
  input = [{
    path  = "/media/photos"
    name  = "photos"
    photo = true
    music = false
    video = false
  }]
}

resource "synology_media_indexing_folders" "test" {
  folders = terraform_data.source.output
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, body),
					Check:  resource.TestCheckResourceAttr("synology_media_indexing_folders.test", "folders.#", "1"),
				}},
			})
		})
	}
}

func TestMediaIndexingFoldersValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	folder := func(path, name string) string {
		return fmt.Sprintf("{ path = %q, name = %q, photo = true, music = false, video = false }", path, name)
	}

	steps := []resource.TestStep{}
	for list, want := range map[string]string{
		folder("photo", "a"): `Invalid path`,
		folder("/photo", "a") + ", " + folder("/photo", "b"): `"/photo" is listed twice`,
	} {
		steps = append(steps, resource.TestStep{
			Config:      acctest.FakeConfig(f, "resource \"synology_media_indexing_folders\" \"test\" {\n  folders = ["+list+"]\n}\n"),
			ExpectError: regexp.MustCompile(want),
		})
	}

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})
}

// The stale-plan guard itself: a folder added in DSM after the plan stops
// the apply, and nothing is written.
func TestMediaIndexingFoldersChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: foldersConfig(f, false)},
			{
				Config: foldersConfig(f, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.AddMediaFolder("/media/new", "new", false, "video") }),
				}},
				ExpectError: regexp.MustCompile(`Indexed folders changed after the plan`),
			},
		},
	})

	if got := f.MediaFolders(); !slices.Equal(got, []string{"/media/photos", "/media/new"}) {
		t.Errorf("DSM indexes %v; the stale apply must leave the folder added after the plan", got)
	}
}

// A default folder DSM's reply gives in part does not stop a refresh, but the
// list is not written then: it travels whole, and DSM would store the folder
// changed. A folder that may be a default one shows, as if it were none.
func TestMediaIndexingFoldersIncompleteReply(t *testing.T) {
	t.Parallel()

	const setAPI = "SYNO.Core.MediaIndexing.IndexFolder.set"

	for key, tc := range map[string]struct {
		had any
		// shown is how many folders state holds while the field is missing.
		shown string
	}{
		"name":    {"photo", "1"},
		"types":   {[]string{"photo", "video"}, "1"},
		"default": {true, "2"},
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.AddMediaFolder("/photo", "photo", true, "photo", "video")

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: foldersConfig(f, false)},
					{
						PreConfig:          func() { f.ChangeMediaFolder("/photo", key, nil) },
						RefreshState:       true,
						ExpectNonEmptyPlan: key == "default",
						Check:              resource.TestCheckResourceAttr("synology_media_indexing_folders.test", "folders.#", tc.shown),
					},
					{
						Config:      foldersConfig(f, true),
						ExpectError: regexp.MustCompile(`its\s+reply\s+lacks\s+` + key + `\s+of\s+/photo`),
					},
					{
						PreConfig: func() {
							if n := f.Calls(setAPI); n != 1 {
								t.Errorf("%d set calls, want the first step's only", n)
							}

							f.ChangeMediaFolder("/photo", key, tc.had)
						},
						Config: foldersConfig(f, true),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("synology_media_indexing_folders.test", "folders.#", "1"),
							resource.TestCheckTypeSetElemNestedAttrs("synology_media_indexing_folders.test", "folders.*", map[string]string{"music": "true"}),
							acctest.FakeCalls(f, setAPI, 2),
						),
					},
				},
			})

			if got := f.MediaFolders(); !slices.Equal(got, []string{"/photo", "/media/photos"}) {
				t.Errorf("DSM indexes %v; the default folder must stay", got)
			}
		})
	}
}

// A create refused because of an incomplete reply leaves nothing in state, so
// the next apply creates the resource instead of replacing a tainted one.
func TestMediaIndexingFoldersCreateOnIncompleteReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/photo", "photo", true, "photo", "video")
	f.ChangeMediaFolder("/photo", "types", nil)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      foldersConfig(f, false),
				ExpectError: regexp.MustCompile(`its\s+reply\s+lacks\s+types\s+of\s+/photo`),
			},
			{
				PreConfig: func() { f.ChangeMediaFolder("/photo", "types", []string{"photo", "video"}) },
				Config:    foldersConfig(f, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_media_indexing_folders.test", plancheck.ResourceActionCreate)},
				},
				Check: acctest.FakeCalls(f, "SYNO.Core.MediaIndexing.IndexFolder.set", 1),
			},
		},
	})
}

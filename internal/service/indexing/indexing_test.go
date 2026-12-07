package indexing_test

import (
	"context"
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
		`thumbnail_quality = "best"`: `thumbnail_quality must be`,
		`schedule_days = [7]`:        `days from 0 \(Sunday\) to 6`,
		`schedule_hours = 0`:         `schedule_hours is out of range`,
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

// schedule_days configured while DSM indexes "always" and schedule_mode is
// left unset: DSM takes the days only with schedule mode, so the write is
// refused instead of sending the mode alone and waiting for days that never
// show.
func TestMediaIndexingScheduleInAlwaysMode(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      acctest.FakeConfig(f, `resource "synology_media_indexing" "test" { schedule_days = [1, 2] }`),
				ExpectError: regexp.MustCompile(`(?s)DSM\s+indexes\s+always,\s+and\s+takes\s+schedule_days\s+only\s+in\s+schedule\s+mode`),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_media_indexing" "test" {
  schedule_mode = "always"
  schedule_hours = 2
}
`),
				ExpectError: regexp.MustCompile(`schedule_hours applies only in schedule mode`),
			},
		},
	})

	if n := f.Calls(schedulerAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a refused schedule writes nothing", n)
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

// folders computed from another resource: validation skips what it cannot
// know yet.
func TestMediaIndexingFoldersUnknownAtValidate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "terraform_data" "path" {
  input = "/media/photos"
}

resource "synology_media_indexing_folders" "test" {
  folders = [{
    path  = terraform_data.path.output
    name  = "photos"
    photo = true
    music = false
    video = false
  }]
}
`),
		}},
	})
}

// A path DSM indexes as a default folder, listed in the configuration, is
// refused: the write keeps DSM's default folders as they are, so it would
// carry the folder twice.
func TestMediaIndexingFoldersDefaultListed(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/photo", "photo", true, "photo")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_media_indexing_folders" "test" {
  folders = [{
    path  = "/photo"
    name  = "photo"
    photo = true
    music = false
    video = false
  }]
}
`),
			ExpectError: regexp.MustCompile(`(?s)DSM\s+indexes\s+"/photo"\s+as\s+a\s+default\s+folder`),
		}},
	})

	if got := f.MediaFolders(); !slices.Equal(got, []string{"/photo"}) {
		t.Errorf("DSM indexes %v", got)
	}
}

type addMediaAfterPlan struct{ f *dsmfake.Fake }

func (a addMediaAfterPlan) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	a.f.AddMediaFolder("/media/new", "new", false, "video")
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
				Config:           foldersConfig(f, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{addMediaAfterPlan{f: f}}},
				ExpectError:      regexp.MustCompile(`Indexed folders changed after the plan`),
			},
		},
	})

	if got := f.MediaFolders(); !slices.Equal(got, []string{"/media/photos", "/media/new"}) {
		t.Errorf("DSM indexes %v; the stale apply must leave the folder added after the plan", got)
	}
}

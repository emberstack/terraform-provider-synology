package universalsearch_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	folderAPI   = "SYNO.Finder.FileIndexing.Folder"
	settingsAPI = "SYNO.Finder.Settings"
)

func fakeWithFolder(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "docs", "vol_path": "/volume1", "uuid": "u1"}}
	f.AddFolder("/docs/manuals")

	return f
}

func folderConfig(f *dsmfake.Fake, name string, photo bool) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_universal_search_folder" "test" {
  path     = "/docs/manuals"
  name     = %q
  document = true
  photo    = %t
}
`, name, photo))
}

func indexed(f *dsmfake.Fake, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, found := f.SearchFolder("/docs/manuals")
		if !found || fmt.Sprint(got[key]) != fmt.Sprint(want) {
			return fmt.Errorf("DSM's folder %s = %v (found %v), want %v", key, got[key], found, want)
		}

		return nil
	}
}

func TestUniversalSearchFolder(t *testing.T) {
	t.Parallel()

	f := fakeWithFolder(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if _, found := f.SearchFolder("/docs/manuals"); found {
				return fmt.Errorf("the folder is still indexed")
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: folderConfig(f, "manuals", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					indexed(f, "document", true),
					indexed(f, "audio", false),
					resource.TestCheckResourceAttr("synology_universal_search_folder.test", "video", "false"),
				),
			},
			{
				Config: folderConfig(f, "guides", true),
				Check:  resource.ComposeAggregateTestCheckFunc(indexed(f, "name", "guides"), indexed(f, "photo", true)),
			},
			{
				ResourceName: "synology_universal_search_folder.test", ImportState: true, ImportStateId: "/docs/manuals",
				ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "path",
			},
			{ResourceName: "synology_universal_search_folder.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

func TestUniversalSearchFolderRefusals(t *testing.T) {
	t.Parallel()

	f := fakeWithFolder(t)
	f.AddSearchFolder("/docs/manuals", "manuals")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			// A folder DSM indexes already is never adopted.
			{Config: folderConfig(f, "manuals", false), ExpectError: regexp.MustCompile(`Universal Search already indexes "/docs/manuals"`)},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_universal_search_folder" "test" {
  path = "docs/x"
  name = "x"
}
`),
				ExpectError: regexp.MustCompile(`Invalid path`),
			},
		},
	})

	if n := f.Calls(folderAPI + ".add"); n != 0 {
		t.Errorf("%d add calls; a refused folder writes nothing", n)
	}
}

// DSM answers 901 to an add of a folder indexed in the meantime.
func TestUniversalSearchFolderAddRace(t *testing.T) {
	t.Parallel()

	f := fakeWithFolder(t)
	f.FailOnce(folderAPI+".add", 901)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps:                    []resource.TestStep{{Config: folderConfig(f, "manuals", false), ExpectError: regexp.MustCompile(`already indexes`)}},
	})
}

func TestUniversalSearch(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "synology_universal_search" "test" {
  keyword_filter         = false
  vmtouch_reserve_memory = 40
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_universal_search.test", "preload_indices", "true"),
					func(*terraform.State) error {
						s := f.Settings(settingsAPI)
						if s["enable_keyword_filter"] != false || s["vmtouch_reserve_mem"] != 40.0 || s["enable_preload_indices"] != true {
							return fmt.Errorf("DSM holds %v", s)
						}

						return nil
					},
				),
			},
			{ResourceName: "synology_universal_search.test", ImportState: true, ImportStateId: "universal_search", ImportStateVerify: true},
			{ResourceName: "synology_universal_search.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

// A setting DSM does not report is not sent back as off: the fake answers 120
// to a key it holds no value for.
func TestUniversalSearchUnreportedSetting(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(settingsAPI, "enable_vmtouch", nil)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `resource "synology_universal_search" "test" { keyword_filter = false }`),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.FakeHolds(f, settingsAPI, "enable_keyword_filter", false),
				acctest.FakeHolds(f, settingsAPI, "display_vmtouch_option", true),
				resource.TestCheckNoResourceAttr("synology_universal_search.test", "vmtouch_enabled"),
			),
		}},
	})
}

// An edit sends back the privileged flag, owner and group DSM keeps for the
// folder, as DSM's form does, so none of them is reset.
func TestUniversalSearchFolderKeepsRule(t *testing.T) {
	t.Parallel()

	f := fakeWithFolder(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: folderConfig(f, "manuals", false)},
			{
				PreConfig: func() { f.SetSearchFolderRule("/docs/manuals", "another-admin", "administrators", true) },
				Config:    folderConfig(f, "guides", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					indexed(f, "name", "guides"),
					indexed(f, "privileged", true),
					indexed(f, "owner", "another-admin"),
					indexed(f, "group", "administrators"),
				),
			},
		},
	})
}

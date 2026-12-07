package filestation_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// twoShareFake is fileStationFake with a second shared folder, tfacc-t,
// whose recycle bin is off.
func twoShareFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := fileStationFake(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-t", "vol_path": "/volume1", "desc": "", "uuid": "uuid-t",
		"hidden": false, "enable_recycle_bin": false, "recycle_bin_admin_only": false})

	return f
}

// treeConfig is a folder, a folder inside it, a text file and a write-only
// file in that, all referring to their parents, so that they follow a move.
func treeConfig(f *dsmfake.Fake, root string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_folder" "root" {
  path                = %q
  deletion_protection = false
}

resource "synology_filestation_folder" "child" {
  path                = "${synology_filestation_folder.root.path}/child"
  deletion_protection = false
}

resource "synology_filestation_file" "text" {
  path    = "${synology_filestation_folder.child.path}/a.txt"
  content = "text"
}

resource "synology_filestation_file" "secret" {
  path               = "${synology_filestation_folder.child.path}/s.env"
  content_wo         = "TOKEN=1"
  content_wo_version = 1
}
`, root))
}

func expectUpdate(names ...string) resource.ConfigPlanChecks {
	var checks []plancheck.PlanCheck
	for _, n := range names {
		checks = append(checks, plancheck.ExpectResourceAction(n, plancheck.ResourceActionUpdate))
	}

	return resource.ConfigPlanChecks{PreApply: checks}
}

func crtimeKept(f *dsmfake.Fake, p string, want *int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := f.Crtime(p)
		if *want == 0 {
			*want = got
			return nil
		}

		if got != *want {
			return fmt.Errorf("%s has crtime %d, want %d: it was created again, not moved", p, got, *want)
		}

		return nil
	}
}

// A folder renamed, then moved into another shared folder, keeps its
// contents; the folders and files inside follow it in place, each bound to
// the object it manages.
func TestFileStationMoveTree(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)

	var crtime int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-t/moved"),
		Steps: []resource.TestStep{
			{
				Config: treeConfig(f, "/tfacc-s/app"),
				Check: resource.ComposeAggregateTestCheckFunc(
					crtimeKept(f, "/tfacc-s/app/child/s.env", &crtime),
					resource.TestCheckResourceAttrSet("synology_filestation_folder.root", "created_time"),
				),
			},
			{
				Config:           treeConfig(f, "/tfacc-s/renamed"),
				ConfigPlanChecks: expectUpdate("synology_filestation_folder.root", "synology_filestation_folder.child", "synology_filestation_file.text", "synology_filestation_file.secret"),
				Check: resource.ComposeAggregateTestCheckFunc(
					pathGone(f, "/tfacc-s/app"),
					fileHolds(f, "/tfacc-s/renamed/child/a.txt", "text"),
					fileHolds(f, "/tfacc-s/renamed/child/s.env", "TOKEN=1"),
					crtimeKept(f, "/tfacc-s/renamed/child/s.env", &crtime),
					resource.TestCheckResourceAttr("synology_filestation_folder.root", "id", "/tfacc-s/renamed"),
					resource.TestCheckResourceAttr("synology_filestation_folder.child", "real_path", "/volume1/tfacc-s/renamed/child"),
					resource.TestCheckResourceAttr("synology_filestation_file.secret", "path", "/tfacc-s/renamed/child/s.env"),
				),
			},
			{
				Config:           treeConfig(f, "/tfacc-t/moved"),
				ConfigPlanChecks: expectUpdate("synology_filestation_folder.root"),
				Check: resource.ComposeAggregateTestCheckFunc(
					pathGone(f, "/tfacc-s/renamed"),
					fileHolds(f, "/tfacc-t/moved/child/a.txt", "text"),
					crtimeKept(f, "/tfacc-t/moved/child/s.env", &crtime),
					resource.TestCheckResourceAttr("synology_filestation_file.text", "real_path", "/volume1/tfacc-t/moved/child/a.txt"),
				),
			},
			{
				Config:   treeConfig(f, "/tfacc-t/moved"),
				PlanOnly: true,
			},
			{
				// The identity follows the path.
				Config:          treeConfig(f, "/tfacc-t/moved"),
				ResourceName:    "synology_filestation_file.text",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 2 {
		t.Errorf("%d uploads were sent; a move must not upload again", n)
	}
}

// A file is renamed, moved to another folder, and both at once; the content
// changes in the same apply as a move.
func TestFileStationMoveFile(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)
	f.AddFolder("/tfacc-t/dir")

	config := func(p, content string) string {
		return fileConfig(f, fmt.Sprintf("  path    = %q\n  content = %q", p, content))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/a.txt", "x")},
			{
				Config:           config("/tfacc-s/b.txt", "x"),
				ConfigPlanChecks: expectUpdate("synology_filestation_file.test"),
				Check:            resource.ComposeAggregateTestCheckFunc(pathGone(f, "/tfacc-s/a.txt"), fileHolds(f, "/tfacc-s/b.txt", "x")),
			},
			{
				Config: config("/tfacc-t/dir/b.txt", "x"),
				Check:  resource.ComposeAggregateTestCheckFunc(pathGone(f, "/tfacc-s/b.txt"), fileHolds(f, "/tfacc-t/dir/b.txt", "x")),
			},
			{
				Config: config("/tfacc-s/c.txt", "y"),
				Check: resource.ComposeAggregateTestCheckFunc(
					pathGone(f, "/tfacc-t/dir/b.txt"),
					fileHolds(f, "/tfacc-s/c.txt", "y"),
					resource.TestCheckResourceAttr("synology_filestation_file.test", "id", "/tfacc-s/c.txt"),
				),
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 2 {
		t.Errorf("%d uploads were sent, want 2: the create and the content change", n)
	}
}

// When both the old name is taken in the new folder and the new name in the
// old one, the move would have to overwrite: it is refused.
func TestFileStationMoveAndRenameBlocked(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)
	f.AddFile("/tfacc-t/a.txt", []byte("theirs"))
	f.AddFile("/tfacc-s/b.txt", []byte("theirs too"))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: fileConfig(f, "  path = \"/tfacc-s/a.txt\"\n  content = \"x\"")},
			{
				Config:      fileConfig(f, "  path = \"/tfacc-t/b.txt\"\n  content = \"x\""),
				ExpectError: regexp.MustCompile(`Cannot move and rename in one step`),
			},
			{
				// The move-first order works once the old name is free there.
				PreConfig: func() { f.RemovePath("/tfacc-t/a.txt") },
				Config:    fileConfig(f, "  path = \"/tfacc-t/b.txt\"\n  content = \"x\""),
				Check:     fileHolds(f, "/tfacc-t/b.txt", "x"),
			},
		},
	})
}

func TestFileStationMoveRefusals(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")},
			{
				Config:      folderConfig(f, "  path = \"/tfacc-s/app/inner\"\n  deletion_protection = false"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Cannot move a folder into itself`),
			},
			{
				PreConfig:   func() { f.AddFolder("/tfacc-s/taken") },
				Config:      folderConfig(f, "  path = \"/tfacc-s/taken\"\n  deletion_protection = false"),
				ExpectError: regexp.MustCompile(`(?s)Destination exists.*/tfacc-s/taken`),
			},
			{
				Config:      folderConfig(f, "  path = \"/tfacc-t/missing/app\"\n  deletion_protection = false"),
				ExpectError: regexp.MustCompile(`(?s)Destination folder is missing.*/tfacc-t/missing`),
			},
		},
	})

	if f.IsFolder("/tfacc-s/app/inner") || !f.IsFolder("/tfacc-s/taken") {
		t.Fatal("a refused move changed DSM")
	}
}

// A move whose reply was lost, or whose task DSM dropped, is decided by
// reading, never sent again.
func TestFileStationMoveOutcomeUnknown(t *testing.T) {
	t.Parallel()

	for name, fail := range map[string]func(*dsmfake.Fake){
		"lost start reply": func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.FileStation.CopyMove.start", 100) },
		"task dropped":     func(f *dsmfake.Fake) { f.FailOnce("SYNO.FileStation.CopyMove.status", 599) },
		"slow task":        func(f *dsmfake.Fake) { f.SetTaskPolls(2) },
		"lost rename":      func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.FileStation.Rename.rename", 100) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := twoShareFake(t)
			f.AddFolder("/tfacc-t/dir")

			to := "/tfacc-t/dir/app"
			if name == "lost rename" {
				to = "/tfacc-s/renamed"
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")},
					{
						PreConfig: func() { fail(f) },
						Config:    folderConfig(f, fmt.Sprintf("  path = %q\n  deletion_protection = false", to)),
						Check:     isFolder(f, to),
					},
				},
			})

			if n := f.Calls("SYNO.FileStation.CopyMove.start") + f.Calls("SYNO.FileStation.Rename.rename"); n != 1 {
				t.Errorf("%d moves were sent, want 1", n)
			}
		})
	}
}

// force_destroy deletes a folder with contents; the recycle bin keeps them.
// A folder that holds a mount point is never deleted recursively.
func TestFileStationFolderForceDestroy(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false\n  force_destroy = true")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/app"),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr("synology_filestation_folder.test", "force_destroy", "true"),
			},
			{
				PreConfig: func() {
					f.AddFile("/tfacc-s/app/x/y/data.bin", []byte{0, 1})
					f.AddFile("/tfacc-s/app/iso/image.iso", []byte("iso"))
					f.AddFolder("/tfacc-s/app/mnt")
					f.MountISO("/tfacc-s/app/iso/image.iso", "/tfacc-s/app/mnt")
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Folder holds a mount point`),
			},
			{
				PreConfig: func() {
					if !f.PathExists("/tfacc-s/app/x/y/data.bin") {
						t.Fatal("the refused destroy deleted content")
					}

					f.UnmountISO("/tfacc-s/app/mnt")
					f.SetTaskPolls(1)
				},
				Config:  config,
				Destroy: true,
				Check: func(*terraform.State) error {
					if _, ok := f.FileContent("/tfacc-s/#recycle/app/x/y/data.bin"); !ok {
						return fmt.Errorf("the recycle bin does not hold the deleted content")
					}

					return nil
				},
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Delete.start"); n != 1 {
		t.Errorf("%d recursive deletes were sent, want 1", n)
	}
}

// A folder whose parent's move took it to its new path is the same folder
// only when its creation time matches; any other folder there is refused,
// never adopted.
func TestFileStationMoveCascadeRefusesAnotherObject(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	config := func(root string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_folder" "root" {
  path                = %q
  deletion_protection = false
  force_destroy       = true
}

resource "synology_filestation_folder" "child" {
  path                = "${synology_filestation_folder.root.path}/child"
  deletion_protection = false
}
`, root))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/app")},
			{
				PreConfig: func() {
					// Right after the parent's rename, someone replaces the
					// child with a new folder of the same name.
					f.AfterOnce("SYNO.FileStation.Rename.rename", func() {
						f.RemovePath("/tfacc-s/new/child")
						f.AddFolder("/tfacc-s/new/child")
					})
				},
				Config:      config("/tfacc-s/new"),
				ExpectError: regexp.MustCompile(`(?s)Destination exists.*not the one Terraform manages`),
			},
		},
	})
}

// A folder that holds a mount point is not moved: a move between shared
// folders would copy and delete through the mount.
func TestFileStationMoveRefusesAMountInside(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)
	config := func(p string) string {
		return folderConfig(f, fmt.Sprintf("  path = %q\n  deletion_protection = false", p))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/app")},
			{
				PreConfig: func() {
					f.AddFile("/tfacc-s/img.iso", []byte("iso"))
					f.AddFolder("/tfacc-s/app/mnt")
					f.MountISO("/tfacc-s/img.iso", "/tfacc-s/app/mnt")
				},
				Config:      config("/tfacc-t/app"),
				ExpectError: regexp.MustCompile(`Folder holds a mount point`),
			},
			{
				PreConfig: func() {
					f.UnmountISO("/tfacc-s/app/mnt")
					f.RemovePath("/tfacc-s/app/mnt")
				},
				Config: config("/tfacc-t/app"),
				Check:  isFolder(f, "/tfacc-t/app"),
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.CopyMove.start"); n != 1 {
		t.Errorf("%d moves were sent, want 1", n)
	}
}

// A rename DSM acknowledges but never applies is an error after the
// read-back, not a success.
func TestFileStationMoveNotShown(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: fileConfig(f, "  path = \"/tfacc-s/a.txt\"\n  content = \"x\"")},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.FileStation.Rename.rename") },
				Config:      fileConfig(f, "  path = \"/tfacc-s/b.txt\"\n  content = \"x\""),
				ExpectError: regexp.MustCompile(`DSM accepted the move, but did not show it`),
			},
			{
				// State kept the old path, so the next apply moves it.
				Config: fileConfig(f, "  path = \"/tfacc-s/b.txt\"\n  content = \"x\""),
				Check:  fileHolds(f, "/tfacc-s/b.txt", "x"),
			},
		},
	})
}

// A parent folder moved and a child (referring to it) renamed in the same
// apply: the parent's move takes the child to <new parent>/<old name>, which
// is neither its old nor its new path. The child finds itself there, by its
// creation time, and finishes with the rename; the file inside follows.
func TestFileStationParentMoveWithChildRename(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	config := func(root, leaf string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_folder" "root" {
  path                = %q
  deletion_protection = false
}

resource "synology_filestation_folder" "child" {
  path                = "${synology_filestation_folder.root.path}/%s"
  deletion_protection = false
}

resource "synology_filestation_file" "text" {
  path    = "${synology_filestation_folder.child.path}/a.txt"
  content = "text"
}
`, root, leaf))
	}

	var crtime int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/a", "x"), Check: crtimeKept(f, "/tfacc-s/a/x", &crtime)},
			{
				Config: config("/tfacc-s/b", "y"),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, "/tfacc-s/b/y/a.txt", "text"),
					crtimeKept(f, "/tfacc-s/b/y", &crtime),
					pathGone(f, "/tfacc-s/b/x"),
					resource.TestCheckResourceAttr("synology_filestation_folder.child", "path", "/tfacc-s/b/y"),
				),
			},
			{Config: config("/tfacc-s/b", "y"), PlanOnly: true},
		},
	})
}

// The same with content no resource manages: it stays with the folder that
// holds it, and nothing is left behind at <new parent>/<old name>.
func TestFileStationParentMoveWithChildRenameKeepsContent(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	config := func(root, leaf string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_folder" "root" {
  path                = %q
  deletion_protection = false
  force_destroy       = true
}

resource "synology_filestation_folder" "child" {
  path                = "${synology_filestation_folder.root.path}/%s"
  deletion_protection = false
  force_destroy       = true
}
`, root, leaf))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/a", "x")},
			{
				PreConfig: func() { f.AddFile("/tfacc-s/a/x/data.bin", []byte("payload")) },
				Config:    config("/tfacc-s/b", "y"),
				Check:     resource.ComposeAggregateTestCheckFunc(fileHolds(f, "/tfacc-s/b/y/data.bin", "payload"), pathGone(f, "/tfacc-s/b/x")),
			},
		},
	})
}

// A move and rename in one step (/a/x to /b/y) finds the folder half way, at
// /a/y: renamed in DSM during the apply, after the plan. It moves it on from
// there.
func TestFileStationMoveFinishesFromTheNewName(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/a")
	f.AddFolder("/tfacc-s/b")

	config := func(marker, p string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_folder" "marker" {
  path                = %q
  deletion_protection = false
}

resource "synology_filestation_folder" "x" {
  path                = %q
  deletion_protection = false
  depends_on          = [synology_filestation_folder.marker]
}
`, marker, p))
	}

	var crtime int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/m1", "/tfacc-s/a/x"), Check: crtimeKept(f, "/tfacc-s/a/x", &crtime)},
			{
				// The marker's rename runs first; right after it, someone
				// renames x in DSM.
				PreConfig: func() {
					f.AfterOnce("SYNO.FileStation.Rename.rename", func() { f.MovePath("/tfacc-s/a/x", "/tfacc-s/a/y") })
				},
				Config: config("/tfacc-s/m2", "/tfacc-s/b/y"),
				Check:  resource.ComposeAggregateTestCheckFunc(isFolder(f, "/tfacc-s/b/y"), crtimeKept(f, "/tfacc-s/b/y", &crtime), pathGone(f, "/tfacc-s/a/y")),
			},
		},
	})
}

// A rename whose outcome stayed unknown past the read-back keeps the old
// path in state, and says how to take the file on where DSM put it later:
// the next refresh forgets a file that is no longer at the old path, and a
// create never adopts one, so an import of the new path does.
func TestFileStationUnfinishedMoveNextApply(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	b := fileConfig(f, "  path = \"/tfacc-s/b.txt\"\n  content = \"x\"")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: fileConfig(f, "  path = \"/tfacc-s/a.txt\"\n  content = \"x\"")},
			{
				PreConfig:   func() { f.FailOnce("SYNO.FileStation.Rename.rename", 100) },
				Config:      b,
				ExpectError: regexp.MustCompile(`import\s+block\s+for\s+"/tfacc-s/b\.txt"`),
			},
			{
				// DSM finished the rename late.
				PreConfig:   func() { f.MovePath("/tfacc-s/a.txt", "/tfacc-s/b.txt") },
				Config:      b,
				ExpectError: regexp.MustCompile(`Path already exists`),
			},
			{
				Config: b + "\nimport {\n  to = synology_filestation_file.test\n  id = \"/tfacc-s/b.txt\"\n}\n",
				Check:  fileHolds(f, "/tfacc-s/b.txt", "x"),
			},
			{Config: b, PlanOnly: true},
		},
	})
}

// Objects one apply creates side by side often share a creation second. At
// its planned path an object is bound by path and second together, so a
// tree whose children share a second still follows its parent's move.
func TestFileStationMoveTreeWithSameSecondSiblings(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: treeConfig(f, "/tfacc-s/app")},
			{
				PreConfig: func() { f.SetCrtime("/tfacc-s/app/child/a.txt", f.Crtime("/tfacc-s/app/child/s.env")) },
				Config:    treeConfig(f, "/tfacc-s/renamed"),
				Check:     fileHolds(f, "/tfacc-s/renamed/child/s.env", "TOKEN=1"),
			},
		},
	})
}

// siblingsConfig is a root folder holding three folders, a, b and other,
// that refer to it; extra goes into b's block.
func siblingsConfig(f *dsmfake.Fake, root, a, b, extra string) string {
	return siblingsConfigWith(f, root, a, b, "", extra)
}

// siblingsConfigWith is siblingsConfig with aExtra in a's block too.
func siblingsConfigWith(f *dsmfake.Fake, root, a, b, aExtra, bExtra string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_folder" "root" {
  path                = %q
  deletion_protection = false
  force_destroy       = true
}

resource "synology_filestation_folder" "a" {
  path                = "${synology_filestation_folder.root.path}/%s"
  deletion_protection = false
  force_destroy       = true
%s}

resource "synology_filestation_folder" "b" {
  path                = "${synology_filestation_folder.root.path}/%s"
  deletion_protection = false
  force_destroy       = true
%s}

resource "synology_filestation_folder" "other" {
  path                = "${synology_filestation_folder.root.path}/other"
  deletion_protection = false
}
`, root, a, aExtra, b, bExtra))
}

// sameSecond gives the entries at paths the creation time of the first, as
// objects one apply creates side by side on DSM often share a second.
func sameSecond(f *dsmfake.Fake, paths ...string) {
	for _, p := range paths[1:] {
		f.SetCrtime(p, f.Crtime(paths[0]))
	}
}

// A parent folder moved and a child renamed in one apply, beside siblings
// created in the same second: the parent's move keeps the child's name, and
// under its own name the child is bound by name and second, so it is renamed
// on from there with what it holds.
func TestFileStationParentMoveWithChildRenameBesideSameSecondSiblings(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: siblingsConfig(f, "/tfacc-s/app", "a", "b", ""),
				Check: func(*terraform.State) error {
					sameSecond(f, "/tfacc-s/app/a", "/tfacc-s/app/b", "/tfacc-s/app/other")
					f.AddFile("/tfacc-s/app/a/data.bin", []byte("payload"))

					return nil
				},
			},
			{
				Config: siblingsConfig(f, "/tfacc-s/new", "renamed", "b", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, "/tfacc-s/new/renamed/data.bin", "payload"),
					pathGone(f, "/tfacc-s/new/a"),
					isFolder(f, "/tfacc-s/new/b"),
					resource.TestCheckResourceAttr("synology_filestation_folder.a", "path", "/tfacc-s/new/renamed"),
				),
			},
			{Config: siblingsConfig(f, "/tfacc-s/new", "renamed", "b", ""), PlanOnly: true},
		},
	})
}

// notInState checks that Terraform no longer manages the resource address.
func notInState(address string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if _, ok := s.RootModule().Resources[address]; ok {
			return fmt.Errorf("%s is still in state", address)
		}

		return nil
	}
}

// importBlock is an import block for address at id.
func importBlock(address, id string) string {
	return fmt.Sprintf("\nimport {\n  to = %s\n  id = %q\n}\n", address, id)
}

// Two children of one folder trade names while the folder moves: a takes b's
// name, b a new one, and a is moved first. a is found under its own name, by
// name and second; b, at a's planned path, was created in another second. The
// move stops there, since b still holds the name a wants, and state follows a
// to where it stopped. b, whose update never ran, is forgotten by the refresh
// at its old path: imported where the parent's move took it, it moves first,
// and a moves on into the name b freed.
func TestFileStationMoveStopsHalfWayBeforeASibling(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	swapped := siblingsConfigWith(f, "/tfacc-s/new", "b", "c", "  depends_on          = [synology_filestation_folder.b]\n", "") +
		importBlock("synology_filestation_folder.b", "/tfacc-s/new/b")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: siblingsConfig(f, "/tfacc-s/app", "a", "b", ""),
				Check: func(*terraform.State) error {
					f.AddFile("/tfacc-s/app/a/A.txt", []byte("a"))
					f.AddFile("/tfacc-s/app/b/B.txt", []byte("b"))

					return nil
				},
			},
			{
				// b moves only once a has: here a goes first.
				Config:      siblingsConfig(f, "/tfacc-s/new", "b", "c", "  depends_on          = [synology_filestation_folder.a]\n"),
				ExpectError: regexp.MustCompile(`(?s)Destination exists.*/tfacc-s/new/a.*half way to "/tfacc-s/new/b"`),
			},
			{
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.a", "path", "/tfacc-s/new/a"),
					notInState("synology_filestation_folder.b"),
					fileHolds(f, "/tfacc-s/new/a/A.txt", "a"),
					fileHolds(f, "/tfacc-s/new/b/B.txt", "b"),
				),
			},
			{
				Config: swapped,
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, "/tfacc-s/new/b/A.txt", "a"),
					fileHolds(f, "/tfacc-s/new/c/B.txt", "b"),
					pathGone(f, "/tfacc-s/new/a"),
					resource.TestCheckResourceAttr("synology_filestation_folder.a", "path", "/tfacc-s/new/b"),
					resource.TestCheckResourceAttr("synology_filestation_folder.b", "path", "/tfacc-s/new/c"),
				),
			},
			{Config: swapped, PlanOnly: true},
		},
	})
}

// The same trade between two children of one second: a stands under its own
// name, and b, at a's planned path, has a's second too. Either could be a, so
// the provider takes neither for it: the move is refused, naming both paths,
// and nothing is renamed. Both are forgotten by the refresh at their old
// paths; imported where the parent's move took them, b moves first and a
// follows into the name b freed.
func TestFileStationMoveNeverTakesASiblingOfTheSameSecond(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	swapped := siblingsConfigWith(f, "/tfacc-s/new", "b", "c", "  depends_on          = [synology_filestation_folder.b]\n", "") +
		importBlock("synology_filestation_folder.a", "/tfacc-s/new/a") + importBlock("synology_filestation_folder.b", "/tfacc-s/new/b")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: siblingsConfig(f, "/tfacc-s/app", "a", "b", ""),
				Check: func(*terraform.State) error {
					sameSecond(f, "/tfacc-s/app/a", "/tfacc-s/app/b")
					f.AddFile("/tfacc-s/app/a/A.txt", []byte("a"))
					f.AddFile("/tfacc-s/app/b/B.txt", []byte("b"))

					return nil
				},
			},
			{
				// b moves only once a has: here a goes first.
				Config:      siblingsConfig(f, "/tfacc-s/new", "b", "c", "  depends_on          = [synology_filestation_folder.a]\n"),
				ExpectError: regexp.MustCompile(`(?s)Cannot tell the moved folder apart.*"/tfacc-s/new/a".*"/tfacc-s/new/b".*import\s+block`),
			},
			{
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					notInState("synology_filestation_folder.a"),
					notInState("synology_filestation_folder.b"),
					fileHolds(f, "/tfacc-s/new/a/A.txt", "a"),
					fileHolds(f, "/tfacc-s/new/b/B.txt", "b"),
				),
			},
			{
				Config: swapped,
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, "/tfacc-s/new/b/A.txt", "a"),
					fileHolds(f, "/tfacc-s/new/c/B.txt", "b"),
					pathGone(f, "/tfacc-s/new/a"),
					resource.TestCheckResourceAttr("synology_filestation_folder.a", "path", "/tfacc-s/new/b"),
					resource.TestCheckResourceAttr("synology_filestation_folder.b", "path", "/tfacc-s/new/c"),
				),
			},
			{Config: swapped, PlanOnly: true},
		},
	})
}

// Under a name that is not its own, a folder's creation time alone does not
// single it out when a sibling shares the second. Here someone renames the
// child in DSM right after the parent's move, so the child stands at its
// planned path, under its new name, beside a sibling of its second.
func TestFileStationMoveRefusesAnAmbiguousCrtime(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: siblingsConfig(f, "/tfacc-s/app", "a", "b", ""),
				Check: func(*terraform.State) error {
					sameSecond(f, "/tfacc-s/app/a", "/tfacc-s/app/other")
					return nil
				},
			},
			{
				PreConfig: func() {
					f.AfterOnce("SYNO.FileStation.Rename.rename", func() { f.MovePath("/tfacc-s/new/a", "/tfacc-s/new/renamed") })
				},
				Config:      siblingsConfig(f, "/tfacc-s/new", "renamed", "b", ""),
				ExpectError: regexp.MustCompile(`(?s)Cannot tell the moved folder apart.*same second`),
			},
		},
	})
}

// A file found half way through a move by its content alone could be a copy:
// there its creation time must match too. Here, right after the parent
// folder's move, someone replaces the file under its old name with a copy of
// the same content: the copy is neither renamed nor taken for the file.
func TestFileStationMoveNeverTakesACopyHalfWay(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, resource, from, to, body string }{
		{"file", "synology_filestation_file", "x.txt", "y.txt", "  content = \"k\"\n"},
		{"image", "synology_filestation_iso", "data.iso", "disk.iso", "  volume_label = \"data\"\n  files        = { \"readme.txt\" = \"hello\" }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)

			config := func(root, leaf string) string {
				return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_folder" "root" {
  path                = %q
  deletion_protection = false
  force_destroy       = true
}

resource %q "test" {
  path = "${synology_filestation_folder.root.path}/%s"
%s}
`, root, tc.resource, leaf, tc.body))
			}

			copied := "/tfacc-s/b/" + tc.from

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: config("/tfacc-s/a", tc.from)},
					{
						PreConfig: func() {
							f.AfterOnce("SYNO.FileStation.Rename.rename", func() {
								data, _ := f.FileContent(copied)
								f.RemovePath(copied)
								f.AddFile(copied, data)
							})
						},
						Config:      config("/tfacc-s/b", tc.to),
						ExpectError: regexp.MustCompile(`Nothing to move`),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(pathGone(f, "/tfacc-s/b/"+tc.to), func(*terraform.State) error {
							if _, ok := f.FileContent(copied); !ok {
								return fmt.Errorf("the copy left %s", copied)
							}

							return nil
						}),
					},
				},
			})
		})
	}
}

// A child file removed from the configuration while its parent folder moves
// in the same apply is deleted, not left behind at the parent's new path.
func TestFileStationChildDestroyDuringParentMove(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	root := func(p string) string {
		return fmt.Sprintf("\nresource \"synology_filestation_folder\" \"root\" {\n  path = %q\n  deletion_protection = false\n}\n", p)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, root("/tfacc-s/a")+"\nresource \"synology_filestation_file\" \"f\" {\n  path = \"${synology_filestation_folder.root.path}/f.txt\"\n  content = \"x\"\n}\n")},
			{
				Config: acctest.FakeConfig(f, root("/tfacc-s/b")),
				Check:  pathGone(f, "/tfacc-s/b/f.txt"),
			},
		},
	})
}

// A move between shared folders, which DSM carries out as a copy when they
// lie on different volumes, may give the file a new creation time; the plan
// leaves created_time unknown for such a move. This simulates the copy by
// writing the moved file again right after CopyMove.start.
func TestFileStationMoveAcrossSharesMayRenewCrtime(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)
	f.AddFolder("/tfacc-t/dst")

	config := func(p string) string {
		return acctest.FakeConfig(f, fmt.Sprintf("\nresource \"synology_filestation_file\" \"test\" {\n  path    = %q\n  content = \"x\"\n}\n", p))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/a.txt")},
			{
				PreConfig: func() {
					f.AfterOnce("SYNO.FileStation.CopyMove.start", func() {
						f.RemovePath("/tfacc-t/dst/a.txt")
						f.AddFile("/tfacc-t/dst/a.txt", []byte("x"))
					})
				},
				Config: config("/tfacc-t/dst/a.txt"),
			},
			{Config: config("/tfacc-t/dst/a.txt"), PlanOnly: true},
		},
	})
}

// A move and rename in one apply (/a/x to /b/y) is a move, then a rename.
// When the rename does not happen (someone takes y in b right after the
// move, or the rename's reply is lost and DSM never did it), the object is
// half way, at /b/x: state follows it there, instead of keeping /a/x for the
// next refresh to forget, and the next apply moves it on.
func TestFileStationMoveStoppedHalfWayIsFollowed(t *testing.T) {
	t.Parallel()

	kinds := []struct{ name, address, from, to, body string }{
		{"folder", "synology_filestation_folder.test", "x", "y", "  deletion_protection = false\n  force_destroy       = true\n"},
		{"file", "synology_filestation_file.test", "x.txt", "y.txt", "  content = \"k\"\n"},
		{"image", "synology_filestation_iso.test", "x.iso", "y.iso", "  volume_label = \"data\"\n  files        = { \"readme.txt\" = \"hello\" }\n"},
	}

	stops := []struct {
		name string
		stop func(f *dsmfake.Fake, taken string)
		err  string
	}{
		{"name taken", func(f *dsmfake.Fake, taken string) {
			f.AfterOnce("SYNO.FileStation.CopyMove.start", func() { f.AddFile(taken, []byte("other")) })
		}, `Destination exists`},
		{"rename reply lost", func(f *dsmfake.Fake, _ string) { f.FailOnce("SYNO.FileStation.Rename.rename", 100) }, `The move did not complete`},
	}

	for _, k := range kinds {
		for _, s := range stops {
			t.Run(k.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()

				f := fileStationFake(t)
				f.AddFolder("/tfacc-s/a")
				f.AddFolder("/tfacc-s/b")

				typ, _, _ := strings.Cut(k.address, ".")
				config := func(p string) string {
					return acctest.FakeConfig(f, fmt.Sprintf("\nresource %q \"test\" {\n  path = %q\n%s}\n", typ, p, k.body))
				}

				from, halfWay, to := "/tfacc-s/a/"+k.from, "/tfacc-s/b/"+k.from, "/tfacc-s/b/"+k.to

				var crtime int64

				resource.UnitTest(t, resource.TestCase{
					ProtoV6ProviderFactories: acctest.FakeFactories(f),
					Steps: []resource.TestStep{
						{Config: config(from), Check: crtimeKept(f, from, &crtime)},
						{
							PreConfig:   func() { s.stop(f, to) },
							Config:      config(to),
							ExpectError: regexp.MustCompile(s.err),
						},
						{
							RefreshState:       true,
							ExpectNonEmptyPlan: true,
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(k.address, "path", halfWay),
								resource.TestCheckResourceAttr(k.address, "id", halfWay),
								crtimeKept(f, halfWay, &crtime),
							),
						},
						{
							PreConfig: func() {
								if f.PathExists(to) {
									f.RemovePath(to)
								}
							},
							Config: config(to),
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(k.address, "path", to),
								crtimeKept(f, to, &crtime),
								pathGone(f, halfWay),
							),
						},
						{Config: config(to), PlanOnly: true},
					},
				})
			})
		}
	}
}

// A folder found half way through its move (renamed in DSM after a plan made
// without a refresh) that now holds a mount point is not moved on: state
// follows it to where it is.
func TestFileStationMoveRefusedHalfWayIsFollowed(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/a")
	f.AddFolder("/tfacc-s/b")
	f.AddFile("/tfacc-s/data.iso", []byte("image"))

	config := func(p string) string {
		return folderConfig(f, fmt.Sprintf("  path = %q\n  deletion_protection = false\n  force_destroy = true", p))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/a/x")},
			{
				PreConfig: func() {
					f.MovePath("/tfacc-s/a/x", "/tfacc-s/a/y")
					f.AddFolder("/tfacc-s/a/y/inner")
					f.MountISO("/tfacc-s/data.iso", "/tfacc-s/a/y/inner")
				},
				Config:      config("/tfacc-s/b/y"),
				ExpectError: regexp.MustCompile(`Folder holds a mount point`),
			},
			{
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr("synology_filestation_folder.test", "path", "/tfacc-s/a/y"),
			},
			{
				PreConfig: func() { f.UnmountISO("/tfacc-s/a/y/inner") },
				Config:    config("/tfacc-s/b/y"),
				Check:     resource.ComposeAggregateTestCheckFunc(isFolder(f, "/tfacc-s/b/y/inner"), pathGone(f, "/tfacc-s/a/y")),
			},
		},
	})
}

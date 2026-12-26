package filestation_test

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// movedObject is an object a move test moves. Its data is "mine": a file in
// the folder, or the file's content (for an image, any content but "other");
// a stranger is another object of the same kind holding "other".
type movedObject struct {
	name, kind, typ, body, x, y string
	fill                        func(f *dsmfake.Fake, p string)
	stranger                    func(f *dsmfake.Fake, p string)
	holds                       func(f *dsmfake.Fake, p, want string) resource.TestCheckFunc
}

// movedKinds are every kind of object a move binds: by creation time alone
// (boundByTimeKinds), and by content too (a file with content, an image).
func movedKinds() []movedObject {
	return append(boundByTimeKinds(),
		movedObject{
			name: "file", kind: "file", typ: "synology_filestation_file", x: "x.txt", y: "y.txt",
			body:     "  content = \"mine\"\n",
			fill:     func(*dsmfake.Fake, string) {},
			stranger: func(f *dsmfake.Fake, p string) { f.AddFile(p, []byte("other")) },
			holds:    fileContentIs,
		},
		movedObject{
			name: "image", kind: "file", typ: "synology_filestation_iso", x: "x.iso", y: "y.iso",
			body:     "  volume_label = \"data\"\n  files        = { \"readme.txt\" = \"hello\" }\n",
			fill:     func(*dsmfake.Fake, string) {},
			stranger: func(f *dsmfake.Fake, p string) { f.AddFile(p, []byte("other")) },
			holds: func(f *dsmfake.Fake, p, want string) resource.TestCheckFunc {
				if want == "other" {
					return fileContentIs(f, p, want)
				}

				return func(*terraform.State) error {
					if got, ok := f.FileContent(p); !ok || string(got) == "other" {
						return fmt.Errorf("no image at %s", p)
					}

					return nil
				}
			},
		},
	)
}

// boundByTimeKinds are the objects the provider binds by their creation time
// alone once they have left their path in state: a folder, and a write-only
// file.
func boundByTimeKinds() []movedObject {
	return []movedObject{
		{
			name: "folder", kind: "folder", typ: "synology_filestation_folder", x: "x", y: "y",
			body: "  deletion_protection = false\n  force_destroy       = true\n",
			fill: func(f *dsmfake.Fake, p string) { f.AddFile(p+"/DATA.txt", []byte("mine")) },
			stranger: func(f *dsmfake.Fake, p string) {
				f.AddFolder(p)
				f.AddFile(p+"/DATA.txt", []byte("other"))
			},
			holds: func(f *dsmfake.Fake, p, want string) resource.TestCheckFunc {
				return fileContentIs(f, p+"/DATA.txt", want)
			},
		},
		{
			name: "write-only file", kind: "file", typ: "synology_filestation_file", x: "x.txt", y: "y.txt",
			body:     "  content_wo         = \"mine\"\n  content_wo_version = 1\n",
			fill:     func(*dsmfake.Fake, string) {},
			stranger: func(f *dsmfake.Fake, p string) { f.AddFile(p, []byte("other")) },
			holds:    fileContentIs,
		},
	}
}

// config is the object's resource at p.
func (k movedObject) config(f *dsmfake.Fake, p string) string {
	return acctest.FakeConfig(f, fmt.Sprintf("\nresource %q \"test\" {\n  path = %q\n%s}\n", k.typ, p, k.body))
}

func (k movedObject) address() string {
	return k.typ + ".test"
}

// undoStep makes the next request to step, which takes the object from from to
// to, come to nothing: right after it, the object is back at from and a
// stranger stands at to. The provider sees a step DSM acknowledged and did not
// apply, or, with lostReply, one whose reply was lost.
func (k movedObject) undoStep(f *dsmfake.Fake, step, from, to string, lostReply bool) {
	f.AfterOnce(step, func() {
		f.MovePath(to, from)
		k.stranger(f, to)
	})

	if lostReply {
		f.FailAfterOnce(step, 100)
	}
}

// A move and rename in one apply (/a/x to /b/y) while /b/x holds a stranger
// created in the same second: since b/x is taken, the provider renames first,
// to /a/y, and then the move stops, refused (someone takes /b/y right after
// the rename) or with its reply lost and nothing done. The object is at /a/y,
// the one place the rename could have left it: state follows it there, never
// to the stranger at /b/x, which shares its name and second but was there
// before the move began. The next apply moves the object on, and leaves the
// stranger alone.
func TestFileStationMoveStoppedNeverFollowsToTheTakenPlace(t *testing.T) {
	t.Parallel()

	stops := []struct {
		name string
		stop func(f *dsmfake.Fake, to string)
		err  func(halfWay string) string
	}{
		{
			"second step refused",
			func(f *dsmfake.Fake, to string) {
				f.AfterOnce("SYNO.FileStation.Rename.rename", func() { f.AddFile(to, []byte("taken")) })
			},
			func(halfWay string) string {
				return fmt.Sprintf(`(?s)Destination exists.*%q\s+is\s+not\s+moved`, halfWay)
			},
		},
		{
			"reply lost, nothing done",
			func(f *dsmfake.Fake, _ string) { f.FailOnce("SYNO.FileStation.CopyMove.start", 100) },
			func(halfWay string) string {
				return fmt.Sprintf(`(?s)The move did not complete.*State\s+holds\s+%q`, halfWay)
			},
		},
	}

	for _, k := range boundByTimeKinds() {
		for _, s := range stops {
			t.Run(k.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()

				f := fileStationFake(t)
				f.AddFolder("/tfacc-s/a")
				f.AddFolder("/tfacc-s/b")

				from, halfWay, taken, to := "/tfacc-s/a/"+k.x, "/tfacc-s/a/"+k.y, "/tfacc-s/b/"+k.x, "/tfacc-s/b/"+k.y

				resource.UnitTest(t, resource.TestCase{
					ProtoV6ProviderFactories: acctest.FakeFactories(f),
					Steps: []resource.TestStep{
						{Config: k.config(f, from), Check: func(*terraform.State) error {
							k.fill(f, from)
							k.stranger(f, taken)
							setSameSecond(f, from, taken)

							return nil
						}},
						{
							PreConfig:   func() { s.stop(f, to) },
							Config:      k.config(f, to),
							ExpectError: regexp.MustCompile(s.err(halfWay)),
						},
						{
							RefreshState:       true,
							ExpectNonEmptyPlan: true,
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(k.address(), "path", halfWay),
								resource.TestCheckResourceAttr(k.address(), "id", halfWay),
								k.holds(f, halfWay, "mine"),
								k.holds(f, taken, "other"),
							),
						},
						{
							PreConfig: func() {
								if f.PathExists(to) {
									f.RemovePath(to)
								}
							},
							Config: k.config(f, to),
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(k.address(), "path", to),
								k.holds(f, to, "mine"),
								k.holds(f, taken, "other"),
								pathGone(f, halfWay),
							),
						},
						{Config: k.config(f, to), PlanOnly: true},
					},
				})
			})
		}
	}
}

// The object /a/x is renamed to /a/y outside Terraform, and /b/x holds a
// stranger of its second. A plan made without a refresh moves the object to
// /b/y. Once /a/x is gone, the provider looks for the object where a move
// could have left it: under its own name in the new folder, /b/x, which name
// and second bind, and under the new name in the old folder, /a/y, which its
// second binds. Either could be the object, so the provider takes neither: the
// move is refused, naming both, and nothing is moved. The refresh forgets the
// object, and an import block where it is lets the move go ahead.
func TestFileStationMoveWithoutRefreshNeverTakesTheOldNameElsewhere(t *testing.T) {
	t.Parallel()

	for _, k := range boundByTimeKinds() {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, renamed, taken, to := "/tfacc-s/a/"+k.x, "/tfacc-s/a/"+k.y, "/tfacc-s/b/"+k.x, "/tfacc-s/b/"+k.y

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						k.stranger(f, taken)
						setSameSecond(f, from, taken)

						return nil
					}},
					{
						PreConfig: func() { f.MovePath(from, renamed) },
						Config:    k.config(f, to),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Cannot tell the moved %s apart.*%q.*%q.*import\s+block`,
							k.kind, taken, renamed)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							notInState(k.address()),
							k.holds(f, renamed, "mine"),
							k.holds(f, taken, "other"),
							pathGone(f, to),
						),
					},
					{
						Config: k.config(f, to) + importBlock(k.address(), renamed),
						Check: resource.ComposeAggregateTestCheckFunc(
							k.holds(f, to, "mine"),
							k.holds(f, taken, "other"),
							pathGone(f, renamed),
						),
					},
					{Config: k.config(f, to), PlanOnly: true},
				},
			})
		})
	}
}

// A folder moves (/p/app to /q/app) and its child is renamed in the same
// apply. The child is found under its own name in the moved folder, and its
// rename from there is lost, with nothing done: the child is still where the
// steps began, so state follows it there, and the next apply renames it.
func TestFileStationMoveStoppedWhereItBeganIsFollowed(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/p")
	f.AddFolder("/tfacc-s/q")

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
			{Config: config("/tfacc-s/p/app", "a"), Check: func(*terraform.State) error {
				f.AddFile("/tfacc-s/p/app/a/A.txt", []byte("a"))
				return nil
			}},
			{
				PreConfig:   func() { f.FailOnce("SYNO.FileStation.Rename.rename", 100) },
				Config:      config("/tfacc-s/q/app", "renamed"),
				ExpectError: regexp.MustCompile(`(?s)The move did not complete.*State\s+holds\s+"/tfacc-s/q/app/a"`),
			},
			{
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.root", "path", "/tfacc-s/q/app"),
					resource.TestCheckResourceAttr("synology_filestation_folder.child", "path", "/tfacc-s/q/app/a"),
					fileContentIs(f, "/tfacc-s/q/app/a/A.txt", "a"),
				),
			},
			{
				Config: config("/tfacc-s/q/app", "renamed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.child", "path", "/tfacc-s/q/app/renamed"),
					fileContentIs(f, "/tfacc-s/q/app/renamed/A.txt", "a"),
					pathGone(f, "/tfacc-s/q/app/a"),
				),
			},
			{Config: config("/tfacc-s/q/app", "renamed"), PlanOnly: true},
		},
	})
}

// A folder found half way through its move that is itself a mount point is
// not moved on, and state follows it to where it is. DSM shows a mount point
// with the creation time of the image's root, so the folder is found by
// creation time only when state holds that time, as earlier versions of the
// provider recorded while the image was mounted. Here state takes the image's
// time, then the folder is renamed in DSM and the image mounted on it, and a
// plan made without a refresh moves it.
func TestFileStationMountPointFoundHalfWayIsFollowed(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/a")
	f.AddFolder("/tfacc-s/b")
	f.AddFolder("/tfacc-s/img")

	// The time the provider's ISO builder gives every image's root folder.
	imageRoot := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

	config := func(p string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_iso" "image" {
  path         = "/tfacc-s/img/data.iso"
  volume_label = "data"
  files        = { "readme.txt" = "hello" }
}

resource "synology_filestation_folder" "test" {
  path                = %q
  deletion_protection = false
  force_destroy       = true
}
`, p))
	}

	var own int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: config("/tfacc-s/a/x"), Check: func(*terraform.State) error {
				own = f.Crtime("/tfacc-s/a/x")
				f.SetCrtime("/tfacc-s/a/x", imageRoot.Unix())

				return nil
			}},
			{
				RefreshState: true,
				Check:        resource.TestCheckResourceAttr("synology_filestation_folder.test", "created_time", imageRoot.Format(time.RFC3339)),
			},
			{
				PreConfig: func() {
					f.SetCrtime("/tfacc-s/a/x", own)
					f.MovePath("/tfacc-s/a/x", "/tfacc-s/a/y")
					f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/a/y")
				},
				Config:      config("/tfacc-s/b/y"),
				ExpectError: regexp.MustCompile(`A mount point is not moved`),
			},
			{
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr("synology_filestation_folder.test", "path", "/tfacc-s/a/y"),
			},
			{
				PreConfig: func() { f.UnmountISO("/tfacc-s/a/y") },
				Config:    config("/tfacc-s/b/y"),
				Check: resource.ComposeAggregateTestCheckFunc(
					isFolder(f, "/tfacc-s/b/y"),
					pathGone(f, "/tfacc-s/a/y"),
					resource.TestCheckResourceAttr("synology_filestation_folder.test", "path", "/tfacc-s/b/y"),
				),
			},
		},
	})
}

// A move and rename in one apply (/a/x to /b/y), in either step order: right
// after the first step someone takes /b/y with an object of another second,
// and the second step's reply is lost (DSM did nothing). The planned path is
// taken while the object still stands where the first step left it (via), so
// the move is not done, and the stranger at /b/y is never taken for the
// object: state follows the object to via, and the stranger keeps its data,
// also through the destroy.
func TestFileStationMoveReadBackNeverTakesAStranger(t *testing.T) {
	t.Parallel()

	for _, k := range movedKinds() {
		for _, order := range []string{"rename first", "move first"} {
			t.Run(k.name+"/"+order, func(t *testing.T) {
				t.Parallel()

				f := fileStationFake(t)
				f.AddFolder("/tfacc-s/a")
				f.AddFolder("/tfacc-s/b")

				from, to := "/tfacc-s/a/"+k.x, "/tfacc-s/b/"+k.y
				via, first, second := "/tfacc-s/b/"+k.x, "SYNO.FileStation.CopyMove.start", "SYNO.FileStation.Rename.rename"

				if order == "rename first" {
					via, first, second = "/tfacc-s/a/"+k.y, second, first
				}

				// The error lists every place the object could be, the first
				// step's place among them, and says state holds that place.
				notDone := regexp.MustCompile(fmt.Sprintf(`(?s)The move did not complete.*check\s+%q,\s+%q,\s+%q\s+in\s+DSM.*State\s+holds\s+%q`,
					from, via, to, via))

				resource.UnitTest(t, resource.TestCase{
					ProtoV6ProviderFactories: acctest.FakeFactories(f),
					Steps: []resource.TestStep{
						{Config: k.config(f, from), Check: func(*terraform.State) error {
							k.fill(f, from)

							if order == "rename first" {
								// The old name is taken in the new folder.
								f.AddFolder("/tfacc-s/b/" + k.x)
							}

							return nil
						}},
						{
							PreConfig: func() {
								f.AfterOnce(first, func() { k.stranger(f, to) })
								f.FailOnce(second, 100)
							},
							Config:      k.config(f, to),
							ExpectError: notDone,
						},
						{
							RefreshState:       true,
							ExpectNonEmptyPlan: true,
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(k.address(), "path", via),
								k.holds(f, via, "mine"),
								k.holds(f, to, "other"),
							),
						},
					},
					CheckDestroy: k.holds(f, to, "other"),
				})
			})
		}
	}
}

// A move and rename in one apply (/a/x to /b/y) while /b/x is taken: the
// provider renames first, to /a/y, and then the move stops, refused (someone
// takes /b/y right after the rename) or with its reply lost and nothing done.
// /a holds a sibling created in the object's second, but /a/y was free when
// the steps began, so no sibling held that name: the object at /a/y, the one
// place the rename could have left it, is followed there. The next apply
// moves it on, and leaves the sibling alone.
func TestFileStationMoveStoppedBesideASiblingOfItsSecondIsFollowed(t *testing.T) {
	t.Parallel()

	stops := []struct {
		name string
		stop func(f *dsmfake.Fake, to string)
		err  func(halfWay string) string
	}{
		{
			"second step refused",
			func(f *dsmfake.Fake, to string) {
				f.AfterOnce("SYNO.FileStation.Rename.rename", func() { f.AddFile(to, []byte("taken")) })
			},
			func(halfWay string) string {
				return fmt.Sprintf(`(?s)Destination exists.*%q\s+is\s+not\s+moved`, halfWay)
			},
		},
		{
			"reply lost, nothing done",
			func(f *dsmfake.Fake, _ string) { f.FailOnce("SYNO.FileStation.CopyMove.start", 100) },
			func(halfWay string) string {
				return fmt.Sprintf(`(?s)The move did not complete.*State\s+holds\s+%q`, halfWay)
			},
		},
	}

	for _, k := range movedKinds() {
		for _, s := range stops {
			t.Run(k.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()

				f := fileStationFake(t)
				f.AddFolder("/tfacc-s/a")
				f.AddFolder("/tfacc-s/b")

				from, halfWay, taken, to := "/tfacc-s/a/"+k.x, "/tfacc-s/a/"+k.y, "/tfacc-s/b/"+k.x, "/tfacc-s/b/"+k.y
				sibling := "/tfacc-s/a/sibling"

				resource.UnitTest(t, resource.TestCase{
					ProtoV6ProviderFactories: acctest.FakeFactories(f),
					Steps: []resource.TestStep{
						{Config: k.config(f, from), Check: func(*terraform.State) error {
							k.fill(f, from)
							k.stranger(f, taken)
							k.stranger(f, sibling)
							setSameSecond(f, from, sibling)

							return nil
						}},
						{
							PreConfig:   func() { s.stop(f, to) },
							Config:      k.config(f, to),
							ExpectError: regexp.MustCompile(s.err(halfWay)),
						},
						{
							RefreshState:       true,
							ExpectNonEmptyPlan: true,
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(k.address(), "path", halfWay),
								resource.TestCheckResourceAttr(k.address(), "id", halfWay),
								k.holds(f, halfWay, "mine"),
								k.holds(f, sibling, "other"),
							),
						},
						{
							PreConfig: func() {
								if f.PathExists(to) {
									f.RemovePath(to)
								}
							},
							Config: k.config(f, to),
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(k.address(), "path", to),
								k.holds(f, to, "mine"),
								k.holds(f, sibling, "other"),
								k.holds(f, taken, "other"),
								pathGone(f, halfWay),
							),
						},
						{Config: k.config(f, to), PlanOnly: true},
					},
				})
			})
		}
	}
}

// The object /a/x is renamed to /a/y outside Terraform, and /b/x holds an
// entry of the other type (a file where the object is a folder, a folder
// where it is a file) created in the object's second. A plan made without a
// refresh moves the object to /b/y. Only an entry of the object's own type
// can be it, so the object is found at /a/y alone and moved on, and the other
// entry is left alone.
func TestFileStationMoveWithoutRefreshSkipsTheOtherType(t *testing.T) {
	t.Parallel()

	kinds := boundByTimeKinds()

	for i, k := range kinds {
		other := kinds[1-i]

		t.Run(k.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, renamed, taken, to := "/tfacc-s/a/"+k.x, "/tfacc-s/a/"+k.y, "/tfacc-s/b/"+k.x, "/tfacc-s/b/"+k.y

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						other.stranger(f, taken)
						setSameSecond(f, from, taken)

						return nil
					}},
					{
						PreConfig: func() { f.MovePath(from, renamed) },
						Config:    k.config(f, to),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(k.address(), "path", to),
							k.holds(f, to, "mine"),
							other.holds(f, taken, "other"),
							pathGone(f, renamed),
						),
					},
					{Config: k.config(f, to), PlanOnly: true},
				},
			})
		})
	}
}

// A move and rename in one apply (/a/x to /b/y), moved first: right after the
// move someone takes /b/y with an object of another second, and DSM
// acknowledges the rename without applying it. No error says the move
// stopped, so only the read-back decides: the object still stands where the
// move left it (via), so the move is not done, and the stranger at /b/y is
// never taken for the object. State follows the object to via, and the
// stranger keeps its data, also through the destroy.
func TestFileStationMoveSecondStepIgnoredNeverTakesAStranger(t *testing.T) {
	t.Parallel()

	for _, k := range movedKinds() {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, via, to := "/tfacc-s/a/"+k.x, "/tfacc-s/b/"+k.x, "/tfacc-s/b/"+k.y

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						return nil
					}},
					{
						PreConfig: func() {
							f.AfterOnce("SYNO.FileStation.CopyMove.start", func() { k.stranger(f, to) })
							f.IgnoreOnce("SYNO.FileStation.Rename.rename")
						},
						Config: k.config(f, to),
						ExpectError: regexp.MustCompile(fmt.Sprintf(
							`(?s)DSM accepted the move, but did not show it.*check\s+%q,\s+%q,\s+%q\s+in\s+DSM.*State\s+holds\s+%q`,
							from, via, to, via)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(k.address(), "path", via),
							k.holds(f, via, "mine"),
							k.holds(f, to, "other"),
						),
					},
				},
				CheckDestroy: k.holds(f, to, "other"),
			})
		})
	}
}

// A folder's one-step move (a rename, or a move under the same name) does
// nothing: DSM acknowledges the rename without applying it, or the step's
// reply is lost, and someone takes the planned path with a folder of another
// second. The folder is still at its old path, so the move is not done, and
// the stranger at the planned path is never taken for it: state keeps the old
// path, and the stranger keeps its data, also through the destroy.
func TestFileStationMoveOneStepDidNothingNeverTakesAStranger(t *testing.T) {
	t.Parallel()

	k := boundByTimeKinds()[0]

	cases := []struct {
		name, to, method string
		lostReply        bool
		err              string
	}{
		{"rename/acknowledged, not applied", "/tfacc-s/a/y", "SYNO.FileStation.Rename.rename", false, "DSM accepted the move, but did not show it"},
		{"rename/reply lost, nothing done", "/tfacc-s/a/y", "SYNO.FileStation.Rename.rename", true, "The move did not complete"},
		{"move/reply lost, nothing done", "/tfacc-s/b/x", "SYNO.FileStation.CopyMove.start", true, "The move did not complete"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from := "/tfacc-s/a/x"

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						return nil
					}},
					{
						PreConfig: func() { k.undoStep(f, c.method, from, c.to, c.lostReply) },
						Config:    k.config(f, c.to),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)%s.*check\s+%q,\s+%q\s+in\s+DSM.*State\s+holds\s+%q`,
							regexp.QuoteMeta(c.err), from, c.to, from)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(k.address(), "path", from),
							k.holds(f, from, "mine"),
							k.holds(f, c.to, "other"),
						),
					},
				},
				CheckDestroy: k.holds(f, c.to, "other"),
			})
		})
	}
}

// The folder /a/x is moved to /b/x outside Terraform (as a parent folder's
// move would), and a plan made without a refresh moves it to /b/y. It is
// found half way, at /b/x, and renamed from there in one step, which does
// nothing (its reply lost, or acknowledged and not applied), and someone takes
// /b/y with a folder of another second. The folder never left where the step
// began, so the move is not done and the stranger at /b/y is never taken for
// it: state follows the folder to /b/x.
func TestFileStationMoveReadBackHalfWayNeverTakesAStranger(t *testing.T) {
	t.Parallel()

	k := boundByTimeKinds()[0]

	for _, c := range []struct {
		name      string
		lostReply bool
		err       string
	}{
		{"reply lost", true, "The move did not complete"},
		{"acknowledged, not applied", false, "DSM accepted the move, but did not show it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, halfWay, to := "/tfacc-s/a/x", "/tfacc-s/b/x", "/tfacc-s/b/y"

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						return nil
					}},
					{
						PreConfig: func() {
							f.MovePath(from, halfWay)
							k.undoStep(f, "SYNO.FileStation.Rename.rename", halfWay, to, c.lostReply)
						},
						Config:      k.config(f, to),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)%s.*State\s+holds\s+%q`, regexp.QuoteMeta(c.err), halfWay)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(k.address(), "path", halfWay),
							k.holds(f, halfWay, "mine"),
							k.holds(f, to, "other"),
						),
					},
				},
				CheckDestroy: k.holds(f, to, "other"),
			})
		})
	}
}

// A move and rename in one apply (/a/x to /b/y), moved first. The rename to
// /b/y is refused because something took /b/y right after the move. That
// entry binds as the object (the object's second, or for a file bound by its
// content, the object's content), but no step of this apply can have put the
// object at /b/y: DSM refused the only step that would have. The object is at
// /b/x, where the move left it, so state must follow it there, and the entry
// at /b/y must be left alone.
func TestFileStationMoveRefusedStepNeverCountsThePlannedPath(t *testing.T) {
	t.Parallel()

	kinds := movedKinds()
	folder, content := kinds[0], kinds[2]

	cases := []struct {
		name  string
		k     movedObject
		taker func(f *dsmfake.Fake, via, to string)
	}{
		{"folder/same second", folder, func(f *dsmfake.Fake, via, to string) {
			folder.stranger(f, to)
			setSameSecond(f, via, to)
		}},
		{"file/same content", content, func(f *dsmfake.Fake, _, to string) {
			f.AddFile(to, []byte("mine"))
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			k := c.k

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, via, to := "/tfacc-s/a/"+k.x, "/tfacc-s/b/"+k.x, "/tfacc-s/b/"+k.y
			want := "other"

			if k.name == "file" {
				want = "mine"
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						return nil
					}},
					{
						PreConfig:   func() { f.AfterOnce("SYNO.FileStation.CopyMove.start", func() { c.taker(f, via, to) }) },
						Config:      k.config(f, to),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Destination exists.*%q\s+is\s+not\s+renamed`, via)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(k.address(), "path", via),
							k.holds(f, via, "mine"),
							fileContentIs(f, takenFile(k, to), want),
						),
					},
				},
				CheckDestroy: fileContentIs(f, takenFile(k, to), want),
			})
		})
	}
}

// takenFile is the file that holds the data of the entry at p.
func takenFile(k movedObject, p string) string {
	if k.kind == "folder" {
		return p + "/DATA.txt"
	}

	return p
}

// The object /a/x is renamed to /a/y outside Terraform, and /a also holds an
// entry of the other type created in the object's second. A plan made
// without a refresh moves the object to /b/y. Under a name that is not its
// own, the object binds only when nothing else in its folder was created in
// that second, whatever its type: the move is refused, and nothing is moved.
func TestFileStationMoveSiblingOfTheOtherTypeStillCrowds(t *testing.T) {
	t.Parallel()

	kinds := boundByTimeKinds()

	for i, k := range kinds {
		other := kinds[1-i]

		t.Run(k.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, renamed, sibling, to := "/tfacc-s/a/"+k.x, "/tfacc-s/a/"+k.y, "/tfacc-s/a/sibling", "/tfacc-s/b/"+k.y

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						other.stranger(f, sibling)
						setSameSecond(f, from, sibling)

						return nil
					}},
					{
						PreConfig:   func() { f.MovePath(from, renamed) },
						Config:      k.config(f, to),
						ExpectError: regexp.MustCompile(`(?s)Cannot tell the moved .* apart.*holds\s+more\s+than\s+one\s+entry\s+created\s+in\s+the\s+same\s+second`),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							k.holds(f, renamed, "mine"),
							other.holds(f, sibling, "other"),
							pathGone(f, to),
						),
					},
				},
			})
		})
	}
}

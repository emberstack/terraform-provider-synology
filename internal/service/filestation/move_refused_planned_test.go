package filestation_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A move and rename in one apply (/a/x to /b/y), moved first. The rename to
// /b/y is refused because something took /b/y: before the steps began (right
// after the mount check, the last read before them), or right after the move.
// That entry binds as the object (the object's second, or for a file bound by
// its content, the object's content), but no step of this apply can have put
// the object at /b/y: DSM refused the only step that would have. The object
// is at /b/x, where the move left it, so state must follow it there, and the
// entry at /b/y must be left alone.
func TestFileStationMoveRefusedStepNeverCountsThePlannedPath(t *testing.T) {
	t.Parallel()

	kinds := movedKinds()
	folder, content := kinds[0], kinds[2]

	cases := []struct {
		name  string
		k     movedObject
		hook  string
		taker func(f *dsmfake.Fake, via, to string)
	}{
		{"folder/same second, taken before the steps", folder, "SYNO.FileStation.Mount.List.get", func(f *dsmfake.Fake, _, to string) {
			folder.stranger(f, to)
			sameSecond(f, "/tfacc-s/a/x", to)
		}},
		{"folder/same second, taken after the move", folder, "SYNO.FileStation.CopyMove.start", func(f *dsmfake.Fake, via, to string) {
			folder.stranger(f, to)
			sameSecond(f, via, to)
		}},
		{"file/same content, taken after the move", content, "SYNO.FileStation.CopyMove.start", func(f *dsmfake.Fake, _, to string) {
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
						PreConfig:   func() { f.AfterOnce(c.hook, func() { c.taker(f, via, to) }) },
						Config:      k.config(f, to),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Destination exists.*%q\s+is\s+not\s+renamed`, via)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(k.address(), "path", via),
							k.holds(f, via, "mine"),
							fileHolds(f, takenFile(k, to), want),
						),
					},
				},
				CheckDestroy: fileHolds(f, takenFile(k, to), want),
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

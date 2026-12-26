package filestation

import (
	"context"
	"errors"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// fakeClient is a fake DSM with one shared folder, tfacc-s, and a client
// signed in to it.
func fakeClient(t *testing.T) (*dsmfake.Fake, *client.Client) {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "tfacc-s", "vol_path": "/volume1", "desc": "", "uuid": "uuid-s",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}

	c, err := client.New(client.Config{Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close(context.Background()) })

	return f, c
}

// testMove is the move of a folder from oldPath to newPath, whose object same
// recognises.
func testMove(c *client.Client, oldPath, newPath string, same sameObject) move {
	return move{data: &kit.ProviderData{Client: c, ReadBackBudget: time.Second}, oldPath: oldPath, newPath: newPath, isDir: true, same: same}
}

// steps returns the place the first of two steps makes (via) once that step
// was sent and DSM did not refuse it: the second step can stop with the
// object there. A first step DSM refused made nothing. It also reports
// whether the step into the planned path (the only step, or the second of
// two) was sent and DSM did not refuse it: only then can the object stand at
// the planned path after a move that stopped.
func TestMoveStepsReturnsWhereTheStepsCouldLeaveIt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	for _, tc := range []struct {
		name, to, via    string
		prepare          func(f *dsmfake.Fake)
		refused, reached bool
	}{
		{"move refused", "/tfacc-s/b/y", "", func(*dsmfake.Fake) {}, true, false},
		{"move reply lost", "/tfacc-s/b/y", "/tfacc-s/b/x", func(f *dsmfake.Fake) {
			f.AddFolder("/tfacc-s/b")
			f.FailOnce("SYNO.FileStation.CopyMove.start", 100)
		}, false, false},
		{"move done, rename failed", "/tfacc-s/b/y", "/tfacc-s/b/x", func(f *dsmfake.Fake) {
			f.AddFolder("/tfacc-s/b")
			f.FailOnce("SYNO.FileStation.Rename.rename", 1200)
		}, false, true},
		{"move done, rename refused", "/tfacc-s/b/y", "/tfacc-s/b/x", func(f *dsmfake.Fake) {
			f.AddFolder("/tfacc-s/b")
			f.AfterOnce("SYNO.FileStation.CopyMove.start", func() { f.AddFolder("/tfacc-s/b/y") })
		}, true, false},
		{"move and rename done", "/tfacc-s/b/y", "/tfacc-s/b/x", func(f *dsmfake.Fake) { f.AddFolder("/tfacc-s/b") }, false, true},
		{"rename failed, left to the read", "/tfacc-s/b/y", "/tfacc-s/a/y", func(f *dsmfake.Fake) {
			f.AddFolder("/tfacc-s/b/x")
			f.FailOnce("SYNO.FileStation.Rename.rename", 1200)
		}, false, false},
		{"rename done, move refused", "/tfacc-s/b/y", "/tfacc-s/a/y", func(f *dsmfake.Fake) {
			f.AddFolder("/tfacc-s/b/x")
			f.AfterOnce("SYNO.FileStation.Rename.rename", func() { f.AddFolder("/tfacc-s/b/y") })
		}, true, false},
		{"one rename, refused", "/tfacc-s/a/y", "", func(f *dsmfake.Fake) { f.AddFolder("/tfacc-s/a/y") }, true, false},
		{"one rename, failed", "/tfacc-s/a/y", "", func(f *dsmfake.Fake) {
			f.FailOnce("SYNO.FileStation.Rename.rename", 1200)
		}, false, true},
		{"one move, refused", "/tfacc-s/b/x", "", func(*dsmfake.Fake) {}, true, false},
		{"one move, reply lost", "/tfacc-s/b/x", "", func(f *dsmfake.Fake) {
			f.AddFolder("/tfacc-s/b")
			f.FailOnce("SYNO.FileStation.CopyMove.start", 100)
		}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, c := fakeClient(t)
			f.AddFolder("/tfacc-s/a/x")
			tc.prepare(f)

			st := testMove(c, "/tfacc-s/a/x", tc.to, nil).steps(ctx, "/tfacc-s/a/x")
			if st.via != tc.via || st.reached != tc.reached || (st.refused != nil) != tc.refused {
				t.Errorf("via %q (want %q), reached %v (want %v), refused %v (want %v), error %v",
					st.via, tc.via, st.reached, tc.reached, st.refused, tc.refused, st.err)
			}
		})
	}
}

// After a move that stopped, the place the steps began counts with the
// others: an object still there, beside a stranger of its name and second
// where the first step would have put it, is refused as ambiguous, never
// followed to the stranger. The steps cannot leave a stranger there on their
// own (that place was free when they began), but someone working in DSM can.
func TestStoppedAtCountsWhereTheStepsBegan(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f, c := fakeClient(t)
	f.AddFolder("/tfacc-s/a/x")
	f.AddFolder("/tfacc-s/b")

	from, found, err := dsmfilestation.Stat(ctx, c, "/tfacc-s/a/x")
	if err != nil || !found {
		t.Fatalf("stat: %v, %v", found, err)
	}

	same := sameCrtime(c, types.StringValue(unixTime(*from.CrTime)), "x")

	stopped := func() (dsmfilestation.Entry, diag.Diagnostics) {
		var diags diag.Diagnostics

		e := testMove(c, "/tfacc-s/a/x", "/tfacc-s/b/y", same).
			stoppedAt(ctx, from, stepsResult{via: "/tfacc-s/b/x", reached: true}, &diags)

		return e, diags
	}

	// Still where it began, nothing elsewhere: state keeps the old path.
	if e, diags := stopped(); e.Path != "" || diags.HasError() {
		t.Errorf("at its old path: got %q, %v; want nothing to follow and no error", e.Path, diags)
	}

	// A stranger of its name and second where the first step would have put it.
	f.AddFolder("/tfacc-s/b/x")
	f.SetCrtime("/tfacc-s/b/x", *from.CrTime)

	e, diags := stopped()
	if e.Path != "" || !diags.HasError() {
		t.Fatalf("beside a stranger: got %q, %v; want nothing to follow and an error", e.Path, diags)
	}

	if detail := diags[0].Detail(); diags[0].Summary() != "Cannot tell the moved folder apart" ||
		!strings.Contains(detail, `"/tfacc-s/a/x"`) || !strings.Contains(detail, `"/tfacc-s/b/x"`) || !strings.Contains(detail, "import block") {
		t.Errorf("beside a stranger: %s: %s", diags[0].Summary(), detail)
	}

	// Moved there by the first step: followed.
	f.RemovePath("/tfacc-s/b/x")
	f.MovePath("/tfacc-s/a/x", "/tfacc-s/b/x")

	if e, diags := stopped(); e.Path != "/tfacc-s/b/x" || diags.HasError() {
		t.Errorf("moved by the first step: got %q, %v; want /tfacc-s/b/x", e.Path, diags)
	}

	// Someone creates a new folder where the steps began: it was created in
	// another second, so it is not the object, which is still followed.
	f.AddFolder("/tfacc-s/a/x")

	if e, diags := stopped(); e.Path != "/tfacc-s/b/x" || diags.HasError() {
		t.Errorf("moved, a new folder where it began: got %q, %v; want /tfacc-s/b/x", e.Path, diags)
	}

	// And a stranger of its second at the planned path: either could be it.
	f.AddFolder("/tfacc-s/b/y")
	f.SetCrtime("/tfacc-s/b/y", *from.CrTime)

	e, diags = stopped()
	if e.Path != "" || !diags.HasError() {
		t.Fatalf("moved, beside a stranger at the planned path: got %q, %v; want nothing to follow and an error", e.Path, diags)
	}

	if detail := diags[0].Detail(); !strings.Contains(detail, `"/tfacc-s/b/x"`) || !strings.Contains(detail, `"/tfacc-s/b/y"`) {
		t.Errorf("moved, beside a stranger at the planned path: %s: %s", diags[0].Summary(), detail)
	}
}

// After a move that stopped, the place the first of two steps makes and the
// planned path were free when the steps began: there the object's type and
// creation second bind it, also beside a sibling of its second, which cannot
// have held that name.
func TestStoppedAtBindsWhereTheStepsCouldHaveLeftIt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	for _, tc := range []struct{ name, via, newPath, at string }{
		{"first step's place", "/tfacc-s/a/y", "/tfacc-s/b/y", "/tfacc-s/a/y"},
		{"planned path after two steps", "/tfacc-s/a/y", "/tfacc-s/b/y", "/tfacc-s/b/y"},
		{"planned path after one step", "", "/tfacc-s/a/y", "/tfacc-s/a/y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, c := fakeClient(t)
			f.AddFolder("/tfacc-s/a/x")
			f.AddFolder("/tfacc-s/b")

			from, found, err := dsmfilestation.Stat(ctx, c, "/tfacc-s/a/x")
			if err != nil || !found {
				t.Fatalf("stat: %v, %v", found, err)
			}

			f.MovePath("/tfacc-s/a/x", tc.at)

			sibling := path.Dir(tc.at) + "/sibling"
			f.AddFolder(sibling)
			f.SetCrtime(sibling, *from.CrTime)

			var diags diag.Diagnostics

			e := testMove(c, "/tfacc-s/a/x", tc.newPath, sameCrtime(c, types.StringValue(unixTime(*from.CrTime)), "x")).
				stoppedAt(ctx, from, stepsResult{via: tc.via, reached: true}, &diags)
			if e.Path != tc.at || diags.HasError() {
				t.Errorf("got %q, %v; want %s and no error", e.Path, diags, tc.at)
			}
		})
	}
}

// Once a moved object's old path is gone, an entry of its second under a
// name other than its own (the new name in the old folder, or the planned
// path) could be a sibling of that second that held the name: beside another
// entry of that second it binds nothing, and is reported as ambiguous.
func TestLocateUnderAnotherNameBesideASiblingOfItsSecond(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	for _, tc := range []struct{ name, newPath, at string }{
		{"new name in the old folder", "/tfacc-s/b/y", "/tfacc-s/a/y"},
		{"planned path in another folder", "/tfacc-s/b/y", "/tfacc-s/b/y"},
		{"planned path in its folder", "/tfacc-s/a/y", "/tfacc-s/a/y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, c := fakeClient(t)
			f.AddFolder("/tfacc-s/a/x")
			f.AddFolder("/tfacc-s/b")

			from, found, err := dsmfilestation.Stat(ctx, c, "/tfacc-s/a/x")
			if err != nil || !found {
				t.Fatalf("stat: %v, %v", found, err)
			}

			f.MovePath("/tfacc-s/a/x", tc.at)

			sibling := path.Dir(tc.at) + "/sibling"
			f.AddFolder(sibling)
			f.SetCrtime(sibling, *from.CrTime)

			e, ok, err := locate(ctx, c, movePlaces("/tfacc-s/a/x", tc.newPath), true,
				sameCrtime(c, types.StringValue(unixTime(*from.CrTime)), "x"))

			var ambiguous *ambiguousError
			if ok || !errors.As(err, &ambiguous) || ambiguous.folder != path.Dir(tc.at) {
				t.Errorf("got %q, %v, %v; want folder %s reported as ambiguous", e.Path, ok, err, path.Dir(tc.at))
			}
		})
	}
}

// An object bound by its content needs its creation second too wherever it
// could be half way, the place the first of two steps makes included: an
// entry there with the same content and another second is a copy, not the
// object. At the planned path its content alone binds it, since a move to
// another volume may give it a new second.
func TestContentBoundNeedsItsSecondOnlyHalfWay(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	for _, tc := range []struct {
		name, at string
		want     bool
	}{
		{"copy at the first step's place", "/tfacc-s/a/y.txt", false},
		{"copy at the planned path", "/tfacc-s/b/y.txt", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, c := fakeClient(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")
			f.AddFile("/tfacc-s/a/x.txt", []byte("k"))

			from, found, err := dsmfilestation.Stat(ctx, c, "/tfacc-s/a/x.txt")
			if err != nil || !found {
				t.Fatalf("stat: %v, %v", found, err)
			}

			// The object is gone; a copy of its content, created in another
			// second, stands at tc.at.
			f.RemovePath("/tfacc-s/a/x.txt")
			f.AddFile(tc.at, []byte("k"))
			f.SetCrtime(tc.at, *from.CrTime+5)

			same := sameContent(func(context.Context, dsmfilestation.Entry, place) (bool, error) { return true, nil },
				sameCrtime(c, types.StringValue(unixTime(*from.CrTime)), "x.txt"))

			if tc.want {
				e, ok, err := locate(ctx, c, movePlaces("/tfacc-s/a/x.txt", "/tfacc-s/b/y.txt"), false, same)
				if !ok || err != nil || e.Path != tc.at {
					t.Errorf("found %q, %v, %v; want %s bound by its content", e.Path, ok, err, tc.at)
				}

				return
			}

			var diags diag.Diagnostics

			m := testMove(c, "/tfacc-s/a/x.txt", "/tfacc-s/b/y.txt", same)
			m.isDir = false

			e := m.stoppedAt(ctx, from, stepsResult{via: "/tfacc-s/a/y.txt", reached: true}, &diags)
			if e.Path != "" || diags.HasError() {
				t.Errorf("got %q, %v; want nothing followed and no error", e.Path, diags)
			}
		})
	}
}

// After a move that stopped, only an entry of the object's own type where
// the steps began can be the object: a file created there in the second of
// a folder that the first step moved on is not, and the folder is followed.
func TestStoppedAtIgnoresAnotherTypeWhereTheStepsBegan(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f, c := fakeClient(t)
	f.AddFolder("/tfacc-s/a/x")
	f.AddFolder("/tfacc-s/b")

	from, found, err := dsmfilestation.Stat(ctx, c, "/tfacc-s/a/x")
	if err != nil || !found {
		t.Fatalf("stat: %v, %v", found, err)
	}

	f.MovePath("/tfacc-s/a/x", "/tfacc-s/b/x")
	f.AddFile("/tfacc-s/a/x", []byte("other"))
	f.SetCrtime("/tfacc-s/a/x", *from.CrTime)

	var diags diag.Diagnostics

	e := testMove(c, "/tfacc-s/a/x", "/tfacc-s/b/y", sameCrtime(c, types.StringValue(unixTime(*from.CrTime)), "x")).
		stoppedAt(ctx, from, stepsResult{via: "/tfacc-s/b/x", reached: true}, &diags)
	if e.Path != "/tfacc-s/b/x" || diags.HasError() {
		t.Errorf("got %q, %v; want /tfacc-s/b/x and no error", e.Path, diags)
	}
}

// A move that stops with the object away from its old path warns that state
// follows it there, naming the path; one that leaves state at the old path
// says nothing.
func TestStopHalfWayWarnsWhereStateFollows(t *testing.T) {
	t.Parallel()

	m := testMove(nil, "/tfacc-s/a/x", "/tfacc-s/b/y", nil)

	var diags diag.Diagnostics

	res := m.stopHalfWay(dsmfilestation.Entry{Path: "/tfacc-s/a/y"}, &diags)
	if res.entry.Path != "/tfacc-s/a/y" || res.outcome != moveFollowed {
		t.Errorf("followed: got %+v; want the entry, followed", res)
	}

	if len(diags) != 1 || diags.HasError() || diags[0].Summary() != "State follows the folder" || !strings.Contains(diags[0].Detail(), `"/tfacc-s/a/y"`) {
		t.Errorf("followed: diagnostics %v; want one warning that names the path", diags)
	}

	for name, e := range map[string]dsmfilestation.Entry{"not found": {}, "at its old path": {Path: "/tfacc-s/a/x"}} {
		diags = nil

		if res := m.stopHalfWay(e, &diags); res.entry.Path != "" || res.outcome != moveNone || len(diags) != 0 {
			t.Errorf("%s: got %+v, %v; want nothing", name, res, diags)
		}
	}
}

// A folder whose real path DSM did not report cannot be compared with the
// mounts, so it is refused as such, not as one that holds a mount point; with
// nothing mounted, there is nothing to compare.
func TestRefuseMountInsideWithoutARealPath(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f, c := fakeClient(t)
	folder := dsmfilestation.Entry{Path: "/tfacc-s/a", IsDir: true}

	var diags diag.Diagnostics

	if !refuseMountInside(ctx, c, folder, "moved", &diags) || len(diags) != 0 {
		t.Errorf("nothing mounted: %v; want no refusal", diags)
	}

	f.AddFile("/tfacc-s/image.iso", []byte("iso"))
	f.AddFolder("/tfacc-s/mnt")
	f.MountISO("/tfacc-s/image.iso", "/tfacc-s/mnt")

	if refuseMountInside(ctx, c, folder, "moved", &diags) || len(diags) != 1 || diags[0].Summary() != "Cannot check the folder for mount points" {
		t.Errorf("a mount elsewhere: %v; want one error that the folder cannot be checked", diags)
	}
}

// A file whose size DSM does not report is left to the download, which is
// bounded itself.
func TestCheckFileSize(t *testing.T) {
	t.Parallel()

	size := func(n int64) *int64 { return &n }

	for _, tc := range []struct {
		name string
		size *int64
		ok   bool
	}{
		{"not reported", nil, true},
		{"at the limit", size(client.MaxTransferBytes), true},
		{"over the limit", size(client.MaxTransferBytes + 1), false},
	} {
		var diags diag.Diagnostics

		if ok := checkFileSize(dsmfilestation.Entry{Path: "/tfacc-s/a", Size: tc.size}, &diags); ok != tc.ok || diags.HasError() == tc.ok {
			t.Errorf("%s: got %v, %v; want %v", tc.name, ok, diags, tc.ok)
		}
	}
}

// A task that outlasts its budget: a move is decided by reading DSM, which
// shows it done here, and an MD5 task is an error. It changes the budgets, so
// it is not parallel.
func TestTasksThatOutlastTheirBudget(t *testing.T) {
	defer func(task, md5 time.Duration) { taskBudget, md5Budget = task, md5 }(taskBudget, md5Budget)

	taskBudget, md5Budget = 10*time.Millisecond, 10*time.Millisecond

	ctx := context.Background()

	f, c := fakeClient(t)
	f.SetTaskPolls(1000)
	f.AddFolder("/tfacc-s/a/x")
	f.AddFolder("/tfacc-s/b")
	f.AddFile("/tfacc-s/big", make([]byte, digestThreshold+1))

	var diags diag.Diagnostics

	res := testMove(c, "/tfacc-s/a/x", "/tfacc-s/b/x", nil).relocate(ctx, &diags)
	if res.outcome != moveDone || res.entry.Path != "/tfacc-s/b/x" || len(diags) != 1 || diags[0].Summary() != "DSM reported an error, but the move took effect" {
		t.Errorf("move: got %+v, %v; want it done, with a warning", res, diags)
	}

	big, _, err := dsmfilestation.Stat(ctx, c, "/tfacc-s/big")
	if err != nil {
		t.Fatal(err)
	}

	var timeout *dsmfilestation.TaskTimeoutError
	if _, err := fileHolds(ctx, c, big, make([]byte, digestThreshold+1)); !errors.As(err, &timeout) {
		t.Errorf("MD5: got %v, want a TaskTimeoutError", err)
	}
}

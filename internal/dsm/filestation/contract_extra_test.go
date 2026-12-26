package filestation_test

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // compared with DSM's digest
	"encoding/hex"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/iso"
)

const taskBudget = 2 * time.Minute

// contractExtras is how DSM answers the digests, counts, renames, moves,
// recursive deletes, sharing links and ISO mounts the provider uses, inside
// two shared folders of its own: one with the recycle bin on, one without.
func contractExtras(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	nameA, nameB := dsmtest.Prefix+token+"-fsa", dsmtest.Prefix+token+"-fsb"
	a, b := "/"+nameA, "/"+nameB

	if err := share.Create(ctx, c, nameA, share.Settings{Volume: volume, RecycleBin: true}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if err := share.Create(ctx, c, nameB, share.Settings{Volume: volume}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	defer func() {
		for _, n := range []string{nameA, nameB} {
			if err := share.Delete(ctx, c, n); err != nil {
				t.Errorf("delete shared folder: %v", err)
			}
		}
	}()

	upload := func(p string, data []byte) {
		t.Helper()

		if _, err := filestation.Upload(ctx, c, p, data, false, true); err != nil {
			t.Fatalf("upload %s: %v", p, err)
		}
	}

	stat := func(p string) (filestation.Entry, bool) {
		t.Helper()

		e, found, err := filestation.Stat(ctx, c, p)
		if err != nil {
			t.Fatalf("getinfo %s: %v", p, err)
		}

		return e, found
	}

	data := bytes.Repeat([]byte{0xff, 0x00, 0x7f}, 1000)
	upload(a+"/d/sub/f.bin", data)
	upload(a+"/d/g.txt", []byte("hello\n"))

	// getinfo reports owner, times, mode and mount type.
	if e, _ := stat(a + "/d/sub/f.bin"); e.CrTime == nil || e.Owner == nil || e.Posix == nil || e.MountPointType == nil || *e.MountPointType != "" {
		t.Errorf("getinfo of a file = %+v", e)
	}

	// MD5 and DirSize run as tasks; DSM drops a task once it reported it
	// finished.
	sum := md5.Sum(data) //nolint:gosec // see the import
	if got, err := filestation.MD5(ctx, c, a+"/d/sub/f.bin", taskBudget); err != nil || got != hex.EncodeToString(sum[:]) {
		t.Errorf("MD5 = %q, %v", got, err)
	}

	if _, err := filestation.MD5(ctx, c, a+"/d/missing.bin", taskBudget); client.ErrorCode(err) != filestation.CodeNoFile {
		t.Errorf("MD5 of a missing file answered %v, want code %d", err, filestation.CodeNoFile)
	}

	if _, err := filestation.WaitTask(ctx, c, filestation.MethodMD5Status, "no-such-task", time.Second); !filestation.IsTaskGone(err) {
		t.Errorf("status of an unknown task answered %v, want code %d", err, filestation.CodeNoSuchTask)
	}

	if got, err := filestation.FolderSize(ctx, c, a+"/d", taskBudget); err != nil || got != (filestation.FolderTotals{Bytes: int64(len(data) + 6), Files: 2, Folders: 1}) {
		t.Errorf("folder size = %+v, %v", got, err)
	}

	// DirSize counts a file as itself, and a missing path as nothing.
	if got, err := filestation.FolderSize(ctx, c, a+"/d/sub/f.bin", taskBudget); err != nil || got != (filestation.FolderTotals{Bytes: int64(len(data)), Files: 1}) {
		t.Errorf("size of a file = %+v, %v", got, err)
	}

	if got, err := filestation.FolderSize(ctx, c, a+"/d/missing", taskBudget); err != nil || got != (filestation.FolderTotals{}) {
		t.Errorf("size of a missing path = %+v, %v; want nothing counted", got, err)
	}

	// Below a missing shared folder the task starts too, and then fails.
	var failed *filestation.TaskFailedError
	if _, err := filestation.FolderSize(ctx, c, "/"+dsmtest.Prefix+token+"-none/missing", taskBudget); !errors.As(err, &failed) ||
		!slices.Equal(failed.Codes, []int{filestation.CodeNotFound}) {
		t.Errorf("size of a path in a missing shared folder answered %v, want a failed task with code %d", err, filestation.CodeNotFound)
	}

	// The upload pre-check writes nothing.
	if ok, err := filestation.CanWrite(ctx, c, a+"/d", "probe.txt", false); err != nil || !ok {
		t.Errorf("write check = %v, %v", ok, err)
	}

	if n, err := filestation.Count(ctx, c, a+"/d"); err != nil || n != 2 {
		t.Errorf("after the write check, count = %d, %v; want 2", n, err)
	}

	// A rename keeps the creation time, and refuses a taken name.
	before, _ := stat(a + "/d/sub")

	if err := filestation.Rename(ctx, c, a+"/d/sub", "g.txt"); client.ErrorCode(err) != filestation.CodeRenameFailed || !slices.Contains(client.InnerCodes(err), filestation.CodeExists) {
		t.Errorf("rename to a taken name answered %v, want %d with per-path %d", err, filestation.CodeRenameFailed, filestation.CodeExists)
	}

	if err := filestation.Rename(ctx, c, a+"/d/sub", "renamed"); err != nil {
		t.Fatalf("rename: %v", err)
	}

	if e, found := stat(a + "/d/renamed"); !found || !e.IsDir || e.CrTime == nil || before.CrTime == nil || *e.CrTime != *before.CrTime {
		t.Errorf("after the rename, getinfo = %+v, %v; crtime was %v", e, found, before.CrTime)
	}

	// A move between shared folders keeps it too; overwrite is never sent,
	// so a taken name is refused before anything moves, and a missing
	// destination too.
	if err := filestation.Move(ctx, c, a+"/d/renamed", b, taskBudget); err != nil {
		t.Fatalf("move: %v", err)
	}

	if e, found := stat(b + "/renamed"); !found || e.CrTime == nil || *e.CrTime != *before.CrTime {
		t.Errorf("after the move, getinfo = %+v, %v", e, found)
	}

	if _, found := stat(a + "/d/renamed"); found {
		t.Error("the moved folder is still at its old path")
	}

	upload(b+"/g.txt", []byte("theirs"))

	if err := filestation.Move(ctx, c, a+"/d/g.txt", b, taskBudget); client.ErrorCode(err) != filestation.CodeMoveFailed || !slices.Contains(client.InnerCodes(err), filestation.CodeMoveConflict) {
		t.Errorf("a move onto a taken name answered %v, want %d with per-path %d", err, filestation.CodeMoveFailed, filestation.CodeMoveConflict)
	}

	if err := filestation.Move(ctx, c, a+"/d/g.txt", b+"/missing", taskBudget); client.ErrorCode(err) != filestation.CodeMoveNoDestination {
		t.Errorf("a move into a missing folder answered %v, want %d", err, filestation.CodeMoveNoDestination)
	}

	// A move into the folder's own subtree starts, then fails.
	if err := filestation.CreateFolder(ctx, c, a+"/d/inner", false); err != nil {
		t.Fatalf("create folder: %v", err)
	}

	if err := filestation.Move(ctx, c, a+"/d", a+"/d/inner", taskBudget); !errors.As(err, &failed) {
		t.Errorf("a move into its own subtree answered %v, want a failed task", err)
	}

	// A recursive delete empties the folder into the recycle bin when it is
	// on, and deletes for good when it is not.
	if err := filestation.DeleteRecursive(ctx, c, a+"/d", taskBudget); err != nil {
		t.Fatalf("recursive delete: %v", err)
	}

	if _, found := stat(a + "/d"); found {
		t.Error("after the recursive delete, the folder is still there")
	}

	if _, found := stat(a + "/#recycle/d/g.txt"); !found {
		t.Error("the recursive delete did not move the content to the recycle bin")
	}

	if err := filestation.DeleteRecursive(ctx, c, b+"/renamed", taskBudget); err != nil {
		t.Fatalf("recursive delete: %v", err)
	}

	if _, found := stat(b + "/renamed"); found {
		t.Error("after the recursive delete, the folder is still there")
	}

	if _, err := filestation.Count(ctx, c, b+"/renamed"); client.ErrorCode(err) != filestation.CodeNotFound {
		t.Errorf("list of a missing folder answered %v, want code %d", err, filestation.CodeNotFound)
	}

	sharingContract(t, c, b, "/"+dsmtest.Prefix+token+"-none")
	mountContract(t, c, b)
}

// sharingContract: a link's id ends its URL; create takes every setting in
// one call; edit resets what it is not given; the unfiltered list is
// complete. missing is the root of a shared folder DSM does not have.
func sharingContract(t *testing.T, c *client.Client, root, missing string) {
	t.Helper()

	ctx := context.Background()

	for p, code := range map[string]int{root + "/missing": filestation.CodeNoPrivilege, missing + "/file": filestation.CodeNotFound} {
		if _, err := filestation.CreateLink(ctx, c, p, filestation.LinkSettings{Protect: filestation.ProtectNone}, client.Secret{}); client.ErrorCode(err) != code {
			t.Errorf("a link to missing %s answered %v, want code %d", p, err, code)
		}
	}

	if _, err := filestation.Upload(ctx, c, root+"/shared.txt", []byte("x"), false, false); err != nil {
		t.Fatalf("upload: %v", err)
	}

	settings := filestation.LinkSettings{Protect: filestation.ProtectPassword, DateExpired: "2031-01-02 03:04:05", ExpireTimes: 5}

	l, err := filestation.CreateLink(ctx, c, root+"/shared.txt", settings, client.NewSecret("tfacc-Pw-1"))
	if err != nil {
		t.Fatalf("create link: %v", err)
	}

	if l.URL == nil || !bytes.HasSuffix([]byte(*l.URL), []byte("/"+l.ID)) || l.Path != root+"/shared.txt" ||
		dsmtest.Str(l.Protect) != filestation.ProtectPassword || !dsmtest.True(l.HasPassword) || dsmtest.Str(l.DateExpired) != settings.DateExpired ||
		l.ExpireTimes == nil || *l.ExpireTimes != 5 {
		t.Errorf("created link = %+v", l)
	}

	// edit without the password keeps it, and resets what it is not given:
	// the provider gives every field.
	users := filestation.LinkSettings{Protect: filestation.ProtectUser, Groups: []string{"administrators"}}
	if err := filestation.EditLink(ctx, c, l.ID, users, client.Secret{}); err != nil {
		t.Fatalf("edit link: %v", err)
	}

	got, found, err := filestation.FindLink(ctx, c, l.ID)
	if err != nil || !found || dsmtest.Str(got.Protect) != filestation.ProtectUser || !slices.Equal(got.Groups, []string{"administrators"}) ||
		dsmtest.Str(got.DateExpired) != "" || got.ExpireTimes == nil || *got.ExpireTimes != 0 {
		t.Errorf("after edit, link = %+v, %v, %v", got, found, err)
	}

	if err := filestation.EditLink(ctx, c, l.ID, settings, client.Secret{}); err != nil {
		t.Fatalf("edit link: %v", err)
	}

	if got, _, err := filestation.FindLink(ctx, c, l.ID); err != nil || dsmtest.Str(got.Protect) != filestation.ProtectPassword {
		t.Errorf("after switching back to a password, link = %+v, %v", got, err)
	}

	if err := filestation.DeleteLink(ctx, c, l.ID); err != nil {
		t.Errorf("delete link: %v", err)
	}

	if _, found, err := filestation.FindLink(ctx, c, l.ID); err != nil || found {
		t.Errorf("after delete, link found = %v, %v", found, err)
	}

	if err := filestation.DeleteLink(ctx, c, l.ID); client.ErrorCode(err) != filestation.CodeBadParameter {
		t.Errorf("deleting a missing link answered %v, want code %d", err, filestation.CodeBadParameter)
	}
}

// mountContract: an ISO image mounts on an empty folder, which then reads
// as a read-only mount point.
func mountContract(t *testing.T, c *client.Client, root string) {
	t.Helper()

	ctx := context.Background()

	img, err := iso.Build("cidata", []iso.File{{Path: "user-data", Data: []byte("#cloud-config\n")}, {Path: "meta-data"}})
	if err != nil {
		t.Fatal(err)
	}

	source, box := root+"/seed.iso", root+"/box"
	point := box + "/mnt"

	if _, err := filestation.Upload(ctx, c, source, img, false, false); err != nil {
		t.Fatalf("upload: %v", err)
	}

	if err := filestation.CreateFolder(ctx, c, point, true); err != nil {
		t.Fatalf("create folder: %v", err)
	}

	if _, err := filestation.Upload(ctx, c, box+"/keep.txt", []byte("x"), false, false); err != nil {
		t.Fatalf("upload: %v", err)
	}

	// A file that is no ISO image is not mounted.
	if err := filestation.MountISO(ctx, c, box+"/keep.txt", point, false); client.ErrorCode(err) != filestation.CodeMountFailed {
		t.Errorf("mount of a text file answered %v, want code %d", err, filestation.CodeMountFailed)
	}

	if err := filestation.MountISO(ctx, c, source, point, false); err != nil {
		t.Fatalf("mount: %v", err)
	}

	folder, _, err := filestation.Stat(ctx, c, point)
	if err != nil || dsmtest.Str(folder.MountPointType) != "iso" {
		t.Errorf("getinfo of the mount point = %+v, %v", folder, err)
	}

	mounts, err := filestation.ListMounts(ctx, c)
	if m, found := mounts.FindISO(folder.RealPath); err != nil || !found || m.Source != folder.RealPath[:len(folder.RealPath)-len(point)]+source || dsmtest.Str(m.AutoMount) != "no" {
		t.Errorf("mount list = %+v, %v", mounts, err)
	}

	if ok, err := filestation.CanWrite(ctx, c, point, "probe.txt", false); err != nil || ok {
		t.Errorf("write check in the mount = %v, %v; want false", ok, err)
	}

	if err := filestation.MountISO(ctx, c, source, point, false); client.ErrorCode(err) != filestation.CodeNotEmpty {
		t.Errorf("mounting on a mount point answered %v, want code %d", err, filestation.CodeNotEmpty)
	}

	// A recursive delete does not unmount: of the mount point it changes
	// nothing, and of a folder around it, it deletes the rest and then fails.
	for _, tc := range []struct {
		path string
		code int
		kept bool
	}{{point, filestation.CodeMountPoint, true}, {box, filestation.CodeDeleteFailed, false}} {
		var failed *filestation.TaskFailedError
		if err := filestation.DeleteRecursive(ctx, c, tc.path, taskBudget); !errors.As(err, &failed) || !slices.Equal(failed.Codes, []int{tc.code}) {
			t.Errorf("recursive delete of %s answered %v, want a failed task with code %d", tc.path, err, tc.code)
		}

		if _, found, err := filestation.Stat(ctx, c, box+"/keep.txt"); err != nil || found != tc.kept {
			t.Errorf("after the delete of %s, the file beside the mount is there %v, %v; want %v", tc.path, found, err, tc.kept)
		}

		if e, found, err := filestation.Stat(ctx, c, point); err != nil || !found || dsmtest.Str(e.MountPointType) != "iso" {
			t.Errorf("after the delete of %s, the mount point = %+v, %v, %v", tc.path, e, found, err)
		}
	}

	if err := filestation.Unmount(ctx, c, point); err != nil {
		t.Errorf("unmount: %v", err)
	}

	if mounts, err := filestation.ListMounts(ctx, c); err != nil {
		t.Errorf("mount list: %v", err)
	} else if _, found := mounts.FindISO(folder.RealPath); found {
		t.Error("after unmount, the mount is still listed")
	}
}

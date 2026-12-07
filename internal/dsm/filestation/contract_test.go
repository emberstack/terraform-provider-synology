package filestation_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.FileStation answers the calls the provider makes,
// including the refusals it relies on, inside a shared folder of its own.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	name := dsmtest.Prefix + token + "-fs"
	root, dir := "/"+name, "/"+name+"/a"

	if err := share.Create(ctx, c, name, share.Settings{Volume: volume}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if e, found, err := filestation.Stat(ctx, c, root); err != nil || !found || !e.IsDir || e.RealPath != volume+root {
		t.Errorf("getinfo of the shared folder = %+v, %v, %v", e, found, err)
	}

	// A missing path is an entry with a code, also under a missing shared
	// folder.
	for _, p := range []string{root + "/nope", "/" + name + "-missing/nope"} {
		if _, found, err := filestation.Stat(ctx, c, p); err != nil || found {
			t.Errorf("getinfo of missing %s = %v, %v", p, found, err)
		}
	}

	if err := filestation.CreateFolder(ctx, c, dir, false); err != nil {
		t.Fatalf("create folder: %v", err)
	}

	createFailed := func(err error, inner int) bool {
		return client.ErrorCode(err) == filestation.CodeCreateFailed && slices.Contains(client.InnerCodes(err), inner)
	}

	if err := filestation.CreateFolder(ctx, c, dir, false); !createFailed(err, filestation.CodeExists) {
		t.Errorf("creating an existing folder answered %v, want %d with per-path %d", err, filestation.CodeCreateFailed, filestation.CodeExists)
	}

	if err := filestation.CreateFolder(ctx, c, root+"/x/y", false); !createFailed(err, filestation.CodeNotFound) {
		t.Errorf("creating a folder without its parent answered %v, want %d with per-path %d", err, filestation.CodeCreateFailed, filestation.CodeNotFound)
	}

	if err := filestation.CreateFolder(ctx, c, root+"/x/y", true); err != nil {
		t.Errorf("creating a folder with its parents: %v", err)
	}

	// With force_parent, an existing folder is not an error.
	if err := filestation.CreateFolder(ctx, c, dir, true); err != nil {
		t.Errorf("creating an existing folder with its parents answered %v, want success", err)
	}

	file, content := dir+"/f.txt", []byte("line one\r\nline two ü\n")

	if skipped, err := filestation.Upload(ctx, c, file, content, false, false); err != nil || skipped {
		t.Fatalf("upload = skipped %v, %v", skipped, err)
	}

	if skipped, err := filestation.Upload(ctx, c, file, []byte("other"), false, false); err != nil || !skipped {
		t.Errorf("an upload without overwrite of an existing file = skipped %v, %v; want it skipped", skipped, err)
	}

	if e, found, err := filestation.Stat(ctx, c, file); err != nil || !found || e.IsDir || e.Size == nil || *e.Size != int64(len(content)) || e.RealPath != volume+file {
		t.Errorf("getinfo of the file = %+v, %v, %v", e, found, err)
	}

	// With create_parents, an upload creates the missing folders.
	if _, err := filestation.Upload(ctx, c, root+"/p/q/h.txt", content, false, true); err != nil {
		t.Errorf("upload with create_parents: %v", err)
	} else if e, found, err := filestation.Stat(ctx, c, root+"/p/q"); err != nil || !found || !e.IsDir {
		t.Errorf("after an upload with create_parents, the folder = %+v, %v, %v", e, found, err)
	}

	if got, err := filestation.Download(ctx, c, file); err != nil || string(got) != string(content) {
		t.Errorf("download = %q, %v; want the bytes uploaded", got, err)
	}

	if _, err := filestation.Upload(ctx, c, file, []byte("new"), true, false); err != nil {
		t.Errorf("upload with overwrite: %v", err)
	}

	if got, err := filestation.Download(ctx, c, file); err != nil || string(got) != "new" {
		t.Errorf("after overwrite, download = %q, %v", got, err)
	}

	// The provider always says whether to overwrite; left out, DSM refuses
	// an existing file.
	params := client.Params{"path": dir, "create_parents": false}
	if err := c.CallUpload(ctx, filestation.MethodUpload, params, "f.txt", []byte("x"), nil); client.ErrorCode(err) != filestation.CodeExists {
		t.Errorf("an upload with overwrite left out answered %v, want code %d", err, filestation.CodeExists)
	}

	if _, err := filestation.Upload(ctx, c, root+"/nope/g.txt", content, false, false); client.ErrorCode(err) != filestation.CodeNotFound {
		t.Errorf("an upload into a missing folder answered %v, want code %d", err, filestation.CodeNotFound)
	}

	var httpErr *client.HTTPError
	if _, err := filestation.Download(ctx, c, dir+"/missing.txt"); !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Errorf("a download of a missing file answered %v, want HTTP 404", err)
	}

	if _, err := filestation.Upload(ctx, c, dir+"/g.txt", []byte("second"), false, false); err != nil {
		t.Errorf("upload: %v", err)
	}

	// list with a limit of one still reports the full total.
	if n, err := filestation.Count(ctx, c, dir); err != nil || n != 2 {
		t.Errorf("count = %d, %v; want 2", n, err)
	}

	// The entries of a folder: its list, then getinfo of every path at once.
	entries, err := filestation.Entries(ctx, c, dir)
	if err != nil || len(entries) != 2 {
		t.Errorf("entries = %d, %v; want 2", len(entries), err)
	}

	for _, e := range entries {
		if e.IsDir || e.CrTime == nil || e.RealPath != volume+e.Path {
			t.Errorf("entry %s = %+v; want a file with its creation time and real path", e.Path, e)
		}
	}

	if err := filestation.Delete(ctx, c, dir); client.ErrorCode(err) != filestation.CodeDeleteFailed {
		t.Errorf("deleting a folder that is not empty answered %v, want code %d", err, filestation.CodeDeleteFailed)
	}

	for _, p := range []string{file, dir + "/g.txt", dir, dir + "/gone"} {
		if err := filestation.Delete(ctx, c, p); err != nil {
			t.Errorf("delete %s: %v", p, err)
		}
	}

	if _, found, err := filestation.Stat(ctx, c, dir); err != nil || found {
		t.Errorf("after delete, getinfo = %v, %v", found, err)
	}

	if err := share.Delete(ctx, c, name); err != nil {
		t.Errorf("delete shared folder: %v", err)
	}
}

func TestFileStationContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")
	contractExtras(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.FileStation.")
}

func TestAccFileStationContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ISOMounts, acctest.SharingLinks, acctest.Shares)

	volume := acctest.ShareVolume(t, c)
	contract(t, c, token, volume)
	contractExtras(t, c, token, volume)
}

package universalsearch_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/universalsearch"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how Universal Search answers: the life of one indexed folder
// in a shared folder of its own, including a second add of the same path,
// and a settings write of the values DSM has.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	shareName := dsmtest.Prefix + token + "-us"
	folder := "/" + shareName + "/docs"

	if err := share.Create(ctx, c, shareName, share.Settings{Volume: volume}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if err := filestation.CreateFolder(ctx, c, folder, false); err != nil {
		t.Fatalf("create folder: %v", err)
	}

	spec := universalsearch.FolderSpec{Path: folder, Name: "docs", Document: true}
	if err := universalsearch.AddFolder(ctx, c, spec); err != nil {
		t.Fatalf("add: %v", err)
	}

	f, found, err := universalsearch.FindFolder(ctx, c, folder)
	if err != nil || !found || dsmtest.Str(f.Name) != "docs" || !dsmtest.True(f.Document) || dsmtest.True(f.Photo) {
		t.Fatalf("after add the folder reads %+v, %v, %v", f, found, err)
	}

	if err := universalsearch.AddFolder(ctx, c, spec); client.ErrorCode(err) != universalsearch.CodeFolderExists {
		t.Errorf("a second add of the same path answered %v, want code %d", err, universalsearch.CodeFolderExists)
	}

	if folders, err := universalsearch.ListFolders(ctx, c); err == nil {
		n := 0

		for _, f := range folders {
			if f.Path == folder {
				n++
			}
		}

		if n != 1 {
			t.Errorf("the path is listed %d times after a second add", n)
		}
	}

	spec.Name, spec.Photo, spec.Document = "manuals", true, false
	if err := universalsearch.SetFolder(ctx, c, spec, f); err != nil {
		t.Fatalf("set: %v", err)
	}

	if f, _, err := universalsearch.FindFolder(ctx, c, folder); err != nil || dsmtest.Str(f.Name) != "manuals" || !dsmtest.True(f.Photo) || dsmtest.True(f.Document) {
		t.Errorf("after set the folder reads %+v, %v", f, err)
	}

	if err := universalsearch.DeleteFolders(ctx, c, folder); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, found, err := universalsearch.FindFolder(ctx, c, folder); err != nil || found {
		t.Errorf("after delete the folder is found %v, %v", found, err)
	}

	if err := universalsearch.DeleteFolders(ctx, c, folder); client.ErrorCode(err) != universalsearch.CodeFolderNotIndexed {
		t.Errorf("a delete of a folder no longer indexed answered %v, want code %d", err, universalsearch.CodeFolderNotIndexed)
	}

	s, err := universalsearch.GetSettings(ctx, c)
	if err != nil || s.KeywordFilter == nil || s.VmtouchReserve == nil {
		t.Fatalf("get settings = %+v, %v", s, err)
	}

	if err := universalsearch.SetSettings(ctx, c, universalsearch.Settings{}, s); err != nil {
		t.Errorf("set settings to what DSM has: %v", err)
	}

	if err := share.Delete(ctx, c, shareName); err != nil {
		t.Errorf("delete shared folder: %v", err)
	}
}

func TestUniversalSearchContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Finder.")
}

func TestAccUniversalSearchContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t, acctest.UniversalSearchFolders, acctest.Shares)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

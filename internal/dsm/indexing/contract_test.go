package indexing_test

import (
	"context"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the Indexing Service answers: the schedule and thumbnail
// quality set to what DSM has, and one media folder of a shared folder of its
// own added to the indexed folders and removed again.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()

	s, err := indexing.GetSchedule(ctx, c)
	if err != nil || s.Mode == nil || s.StartHour == nil || s.Duration == nil {
		t.Fatalf("get schedule = %+v, %v", s, err)
	}

	if err := indexing.SetSchedule(ctx, c, s); err != nil {
		t.Errorf("set schedule: %v", err)
	}

	q, err := indexing.GetThumbnailQuality(ctx, c)
	if err != nil || q == nil {
		t.Fatalf("get thumbnail quality = %v, %v", q, err)
	}

	if err := indexing.SetThumbnailQuality(ctx, c, *q); err != nil {
		t.Errorf("set thumbnail quality: %v", err)
	}

	before, err := indexing.GetFolders(ctx, c)
	if err != nil {
		t.Fatalf("get folders: %v", err)
	}

	for _, f := range before {
		if !f.Default {
			t.Fatalf("DSM indexes %d folders of its own; the contract runs only on a DSM whose list holds default folders only", len(before))
		}
	}

	shareName := dsmtest.Prefix + token + "-mi"
	folder := "/" + shareName + "/media"

	if err := share.Create(ctx, c, shareName, share.Settings{Volume: volume}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if err := filestation.CreateFolder(ctx, c, folder, false); err != nil {
		t.Fatalf("create folder: %v", err)
	}

	t.Cleanup(func() {
		if err := indexing.SetFolders(ctx, c, before); err != nil {
			t.Errorf("restoring the indexed folders: %v", err)
		}
	})

	added := append(slices.Clone(before), indexing.Folder{Path: folder, Name: "media", Types: []string{indexing.TypePhoto}})
	if err := indexing.SetFolders(ctx, c, added); err != nil {
		t.Fatalf("set folders: %v", err)
	}

	got, err := indexing.GetFolders(ctx, c)
	if err != nil {
		t.Fatalf("get folders: %v", err)
	}

	i := slices.IndexFunc(got, func(f indexing.Folder) bool { return f.Path == folder })
	if i < 0 || got[i].Name != "media" || !slices.Equal(got[i].Types, []string{indexing.TypePhoto}) || got[i].Default || !dsmtest.True(got[i].Exists) {
		t.Errorf("after set the folders read %+v", got)
	}

	if err := indexing.SetFolders(ctx, c, before); err != nil {
		t.Fatalf("set folders back: %v", err)
	}

	if got, err := indexing.GetFolders(ctx, c); err != nil || len(got) != len(before) {
		t.Errorf("after the restore the folders read %+v, %v", got, err)
	}
}

func TestIndexingContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.MediaIndexing.")
}

func TestAccIndexingContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t, acctest.Shares)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

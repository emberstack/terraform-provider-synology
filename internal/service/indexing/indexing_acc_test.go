package indexing_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	dsmindexing "github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func ptr[T any](v T) *T { return &v }

type mediaSettings struct {
	quality  string
	schedule dsmindexing.Schedule
}

// TestAccMediaIndexing sets a schedule and the thumbnail quality, and puts
// them back.
func TestAccMediaIndexing(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (mediaSettings, error) {
		q, err := dsmindexing.GetThumbnailQuality(ctx, c)
		if err != nil || q == nil {
			return mediaSettings{}, fmt.Errorf("reading the thumbnail quality: %w", err)
		}

		s, err := dsmindexing.GetSchedule(ctx, c)
		if err != nil {
			return mediaSettings{}, err
		}

		return mediaSettings{quality: *q, schedule: s}, nil
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, m mediaSettings) error {
		if err := dsmindexing.SetThumbnailQuality(ctx, c, m.quality); err != nil {
			return err
		}

		// DSM keeps the days and hours of a schedule that is off: write
		// them in schedule mode first, then the mode.
		days := m.schedule
		days.Mode = ptr(dsmindexing.ModeSchedule)

		if err := dsmindexing.SetSchedule(ctx, c, days); err != nil {
			return err
		}

		return dsmindexing.SetSchedule(ctx, c, m.schedule)
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(`
resource "synology_media_indexing" "test" {
  thumbnail_quality   = "high"
  schedule_mode       = "schedule"
  schedule_days       = [0, 6]
  schedule_start_hour = 2
  schedule_hours      = 3
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_media_indexing.test", "thumbnail_quality", "high"),
					resource.TestCheckResourceAttr("synology_media_indexing.test", "schedule_days.#", "2"),
					resource.TestCheckResourceAttr("synology_media_indexing.test", "schedule_hours", "3"),
				),
			},
			{ResourceName: "synology_media_indexing.test", ImportState: true, ImportStateId: "media_indexing", ImportStateVerify: true},
			{ResourceName: "synology_media_indexing.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				Config: acctest.LiveConfig("resource \"synology_media_indexing\" \"test\" {\n  schedule_mode = \"always\"\n}\n"),
				Check:  resource.TestCheckResourceAttr("synology_media_indexing.test", "schedule_mode", "always"),
			},
		},
	})
}

// TestAccMediaIndexingFolders indexes a media folder of its own, imports the
// list and puts DSM's list back.
func TestAccMediaIndexingFolders(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t, acctest.Shares)
	ctx := context.Background()

	before, err := dsmindexing.GetFolders(ctx, c)
	if err != nil {
		t.Fatalf("reading the indexed folders: %v", err)
	}

	for _, f := range before {
		if !f.Default {
			t.Skip("DSM indexes folders of its own; the test runs only on a DSM whose list holds default folders only")
		}
	}

	shareName := acctest.Prefix + token + "-mi"
	if err := dsmshare.Create(ctx, c, shareName, dsmshare.Settings{Volume: acctest.ShareVolume(t, c)}); err != nil {
		t.Fatalf("creating the shared folder: %v", err)
	}

	folder := "/" + shareName + "/media"
	if err := dsmfilestation.CreateFolder(ctx, c, folder, false); err != nil {
		t.Fatalf("creating the folder: %v", err)
	}

	// Registered after Setup, so it runs before the sweeps delete the
	// shared folder.
	t.Cleanup(func() {
		if err := dsmindexing.SetFolders(ctx, c, before); err != nil {
			t.Errorf("restoring the indexed folders: %v; remove %s in Control Panel > Indexing Service", err, folder)
		}
	})

	config := func(music bool) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_media_indexing_folders" "test" {
  folders = [{
    path  = %q
    name  = "media"
    photo = true
    music = %t
    video = false
  }]
}
`, folder, music))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_media_indexing_folders.test", "folders.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs("synology_media_indexing_folders.test", "folders.*", map[string]string{"photo": "true", "music": "false"}),
				),
			},
			{
				Config: config(true),
				Check:  resource.TestCheckTypeSetElemNestedAttrs("synology_media_indexing_folders.test", "folders.*", map[string]string{"music": "true"}),
			},
			{ResourceName: "synology_media_indexing_folders.test", ImportState: true, ImportStateId: "media_indexing_folders", ImportStateVerify: true},
			{ResourceName: "synology_media_indexing_folders.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

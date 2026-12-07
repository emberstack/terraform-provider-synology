package universalsearch_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	dsmuniversalsearch "github.com/emberstack/terraform-provider-synology/internal/dsm/universalsearch"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// folderIn creates a tfacc- shared folder with a folder in it, which the
// sweeps delete, and returns the folder's path.
func folderIn(t *testing.T, c *client.Client, token, suffix string) string {
	t.Helper()

	ctx := context.Background()
	shareName := acctest.Prefix + token + suffix

	if err := dsmshare.Create(ctx, c, shareName, dsmshare.Settings{Volume: acctest.ShareVolume(t, c)}); err != nil {
		t.Fatalf("creating the shared folder: %v", err)
	}

	folder := "/" + shareName + "/docs"
	if err := dsmfilestation.CreateFolder(ctx, c, folder, false); err != nil {
		t.Fatalf("creating the folder: %v", err)
	}

	return folder
}

// TestAccUniversalSearchFolder indexes a folder of its own, changes what is
// indexed, imports it and stops indexing it.
func TestAccUniversalSearchFolder(t *testing.T) {
	c, token := acctest.Setup(t, acctest.UniversalSearchFolders, acctest.Shares)
	folder := folderIn(t, c, token, "-us")

	config := func(name string, photo bool) string {
		return acctest.LiveConfig(fmt.Sprintf("resource \"synology_universal_search_folder\" \"test\" {\n  path     = %q\n  name     = %q\n  document = true\n  photo    = %t\n}\n", folder, name, photo))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			if _, found, err := dsmuniversalsearch.FindFolder(context.Background(), c, folder); err != nil || found {
				return fmt.Errorf("after destroy the folder is indexed %v, %v", found, err)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config("docs", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_universal_search_folder.test", "document", "true"),
					resource.TestCheckResourceAttr("synology_universal_search_folder.test", "photo", "false"),
				),
			},
			{
				Config: config("manuals", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_universal_search_folder.test", "name", "manuals"),
					resource.TestCheckResourceAttr("synology_universal_search_folder.test", "photo", "true"),
				),
			},
			{ResourceName: "synology_universal_search_folder.test", ImportState: true, ImportStateId: folder, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "path"},
			{ResourceName: "synology_universal_search_folder.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

// TestAccUniversalSearch flips the keyword filter and puts it back.
func TestAccUniversalSearch(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (dsmuniversalsearch.Settings, error) {
		return dsmuniversalsearch.GetSettings(ctx, c)
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, s dsmuniversalsearch.Settings) error {
		now, err := dsmuniversalsearch.GetSettings(ctx, c)
		if err != nil {
			return err
		}

		return dsmuniversalsearch.SetSettings(ctx, c, s, now)
	})

	before, err := read(context.Background())
	if err != nil || before.KeywordFilter == nil {
		t.Fatalf("reading the settings: %v", err)
	}

	config := func(v bool) string {
		return acctest.LiveConfig(fmt.Sprintf("resource \"synology_universal_search\" \"test\" {\n  keyword_filter = %t\n}\n", v))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: config(!*before.KeywordFilter), Check: resource.TestCheckResourceAttr("synology_universal_search.test", "keyword_filter", fmt.Sprint(!*before.KeywordFilter))},
			{ResourceName: "synology_universal_search.test", ImportState: true, ImportStateId: "universal_search", ImportStateVerify: true},
			{ResourceName: "synology_universal_search.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

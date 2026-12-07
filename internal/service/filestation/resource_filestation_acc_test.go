package filestation_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accFileStationConfig(share, volume, content, secret string, secretVersion int) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  recycle_bin         = false
  deletion_protection = false
}

resource "synology_filestation_folder" "app" {
  path                = "/${synology_share.test.name}/app"
  deletion_protection = false
}

resource "synology_filestation_file" "config" {
  path    = "${synology_filestation_folder.app.path}/config.yaml"
  content = %q
}

resource "synology_filestation_file" "secret" {
  path               = "${synology_filestation_folder.app.path}/secret.env"
  content_wo         = %q
  content_wo_version = %d
}
`, share, volume, content, secret, secretVersion))
}

// dsmHolds downloads p with the test's own client and compares it.
func dsmHolds(c *client.Client, p, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := dsmfilestation.Download(context.Background(), c, p)
		if err != nil {
			return fmt.Errorf("downloading %s: %w", p, err)
		}

		if string(got) != want {
			return fmt.Errorf("%s holds %d bytes that differ from the %d expected", p, len(got), len(want))
		}

		return nil
	}
}

// TestAccFileStation runs synology_filestation_folder and
// synology_filestation_file together, inside a tfacc- shared folder the
// configuration creates: create, update, import, and a destroy that must stop
// at a folder holding files Terraform does not manage.
func TestAccFileStation(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	ctx := context.Background()

	share := acctest.Prefix + token + "-files"
	folder := "/" + share + "/app"
	strays := []string{folder + "/not-managed-1.txt", folder + "/not-managed-2.txt"}

	v1 := "name: one\r\nlist:\n  - \u00fc\n"
	v2 := "name: two\n"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			_, found, err := dsmshare.Find(ctx, c, share)
			if err != nil {
				return err
			}

			if found {
				return fmt.Errorf("shared folder %s still exists", share)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: accFileStationConfig(share, volume, v1, "TOKEN=one", 1),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.app", "real_path", volume+folder),
					resource.TestCheckResourceAttr("synology_filestation_file.config", "real_path", volume+folder+"/config.yaml"),
					resource.TestCheckNoResourceAttr("synology_filestation_file.secret", "content"),
					dsmHolds(c, folder+"/config.yaml", v1),
					dsmHolds(c, folder+"/secret.env", "TOKEN=one"),
				),
			},
			{
				Config: accFileStationConfig(share, volume, v2, "TOKEN=two", 2),
				Check: resource.ComposeTestCheckFunc(
					dsmHolds(c, folder+"/config.yaml", v2),
					dsmHolds(c, folder+"/secret.env", "TOKEN=two"),
				),
			},
			{
				ResourceName:      "synology_filestation_file.config",
				ImportState:       true,
				ImportStateId:     folder + "/config.yaml",
				ImportStateVerify: true,
			},
			{
				ResourceName:            "synology_filestation_folder.app",
				ImportState:             true,
				ImportStateId:           folder,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				// Two unmanaged files, so the provider's own count (one item
				// per page) must read DSM's total; the pattern only matches
				// the provider's refusal, not DSM's 900.
				PreConfig: func() {
					for _, stray := range strays {
						if _, err := dsmfilestation.Upload(ctx, c, stray, []byte("left by someone else"), false, false); err != nil {
							t.Fatalf("writing an unmanaged file: %v", err)
						}
					}
				},
				Config:      accFileStationConfig(share, volume, v2, "TOKEN=two", 2),
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Folder is not empty.*holds 2\s+entries`),
			},
			{
				PreConfig: func() {
					for _, stray := range strays {
						if got, err := dsmfilestation.Download(ctx, c, stray); err != nil || string(got) != "left by someone else" {
							t.Fatalf("an unmanaged file did not survive the refused destroy: %v", err)
						}

						if err := dsmfilestation.Delete(ctx, c, stray); err != nil {
							t.Fatalf("removing an unmanaged file: %v", err)
						}
					}
				},
				Config: accFileStationConfig(share, volume, v2, "TOKEN=two", 2),
			},
		},
	})
}

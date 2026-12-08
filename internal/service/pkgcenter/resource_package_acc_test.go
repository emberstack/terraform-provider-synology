package pkgcenter_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// liveStatus checks the test package's status on DSM; "" wants it not
// installed.
func liveStatus(c *client.Client, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		p, found, err := dsmpkgcenter.Find(context.Background(), c, acctest.TestPackage)

		switch {
		case err != nil:
			return err
		case want == "" && found:
			return fmt.Errorf("package %s is still installed", acctest.TestPackage)
		case want != "" && (!found || p.Status == nil || *p.Status != want):
			return fmt.Errorf("package %s installed %v, status %v; want %s", acctest.TestPackage, found, p.Status, want)
		}

		return nil
	}
}

func livePackage(body string) string {
	return acctest.LiveConfig(fmt.Sprintf("resource \"synology_package\" \"test\" {\n  name = %q\n  deletion_protection = false\n%s}\n", acctest.TestPackage, body))
}

func TestAccPackage(t *testing.T) {
	c, _ := acctest.Setup(t)
	acctest.SetupPackage(t, c, acctest.TestPackage, "DocumentViewer")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy:             liveStatus(c, ""),
		Steps: []resource.TestStep{
			{
				// Installed without being started.
				Config: livePackage("  running = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", acctest.TestPackage),
					resource.TestCheckResourceAttr(res, "display_name", "PDF Viewer"),
					resource.TestCheckResourceAttr(res, "volume", "/volume1"),
					resource.TestCheckResourceAttr(res, "status", dsmpkgcenter.StatusStopped),
					resource.TestCheckResourceAttr(res, "startable", "true"),
					resource.TestCheckResourceAttr(res, "install_type", ""),
					resource.TestCheckResourceAttrSet(res, "version"),
					liveStatus(c, dsmpkgcenter.StatusStopped),
				),
			},
			{
				Config: livePackage("  running = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "status", dsmpkgcenter.StatusRunning),
					liveStatus(c, dsmpkgcenter.StatusRunning),
				),
			},
			{
				Config: livePackage("  running = false\n"),
				Check:  liveStatus(c, dsmpkgcenter.StatusStopped),
			},
			{
				// Unset, running is not managed.
				Config:   livePackage(""),
				PlanOnly: true,
			},
			{
				ResourceName:                         res,
				ImportState:                          true,
				ImportStateId:                        acctest.TestPackage,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateVerifyIgnore:              []string{"deletion_protection", "timeouts"},
			},
		},
	})
}

func TestAccPackageDataSources(t *testing.T) {
	acctest.PreCheck(t)
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(fmt.Sprintf(`
data "synology_packages" "all" {}
data "synology_package_catalog" "stable" {}

data "synology_package_eula" "test" {
  name = %q
}
`, acctest.TestPackage)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_packages.all", "packages.0.name"),
				resource.TestCheckResourceAttrSet("data.synology_packages.all", "packages.0.version"),
				resource.TestCheckResourceAttrSet("data.synology_packages.all", "packages.0.status"),
				// DSM always has system packages, installed with it.
				resource.TestCheckTypeSetElemNestedAttrs("data.synology_packages.all", "packages.*", map[string]string{"install_type": "system"}),
				resource.TestCheckTypeSetElemNestedAttrs("data.synology_package_catalog.stable", "packages.*", map[string]string{
					"name": acctest.TestPackage, "display_name": "PDF Viewer", "quick_install": "true", "paid": "false", "beta": "false",
					"depends_on.#": "0",
				}),
				resource.TestCheckResourceAttr("data.synology_package_eula.test", "has_eula", "false"),
				resource.TestCheckResourceAttr("data.synology_package_eula.test", "content_hash", ""),
			),
		}},
	})
}

func TestAccPackageSettings(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	before := acctest.PackageCenterSnapshot(t, c)

	// The test moves to important, or to off when DSM has important.
	flipped, policy := strconv.FormatBool(!before.NotifyOnDesktop), dsmpkgcenter.AutoUpdateImportant
	if before.AutoUpdate == policy {
		policy = dsmpkgcenter.AutoUpdateOff
	}

	config := func(notify string, policy dsmpkgcenter.AutoUpdate) string {
		return acctest.LiveConfig("resource \"synology_package_settings\" \"test\" {\n  notify_on_desktop = " + notify + "\n  auto_update = \"" + string(policy) + "\"\n}\n")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(flipped, policy),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "id", "package_center"),
					resource.TestCheckResourceAttr(settingsRes, "notify_on_desktop", flipped),
					resource.TestCheckResourceAttr(settingsRes, "auto_update", string(policy)),
					func(*terraform.State) error {
						s, err := dsmpkgcenter.GetSettings(context.Background(), c)
						if err == nil && (strconv.FormatBool(s.NotifyOnDesktop) != flipped || s.AutoUpdate != policy) {
							err = fmt.Errorf("DSM shows notify_on_desktop %v, auto_update %q", s.NotifyOnDesktop, s.AutoUpdate)
						}

						return err
					},
				),
			},
			{
				ResourceName:                         settingsRes,
				ImportState:                          true,
				ImportStateId:                        "package_center",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "id",
			},
			{
				Config: config(strconv.FormatBool(before.NotifyOnDesktop), before.AutoUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "notify_on_desktop", strconv.FormatBool(before.NotifyOnDesktop)),
					resource.TestCheckResourceAttr(settingsRes, "auto_update", string(before.AutoUpdate)),
				),
			},
		},
	})
}

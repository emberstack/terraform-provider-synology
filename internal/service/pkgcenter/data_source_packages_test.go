package pkgcenter_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestPackagesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.InstallPackage("PDFViewer", "stop")

	const ds = "data.synology_packages.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_packages" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds, "packages.#", "4"),
				resource.TestCheckResourceAttr(ds, "packages.0.name", "ContainerManager"),
				resource.TestCheckResourceAttr(ds, "packages.0.dsm_apps.#", "1"),
				resource.TestCheckResourceAttr(ds, "packages.0.dsm_apps.0", "SYNO.SDS.ContainerManager.Application"),
				resource.TestCheckResourceAttr(ds, "packages.1.name", "FileStation"),
				resource.TestCheckResourceAttr(ds, "packages.1.install_type", "system"),
				resource.TestCheckResourceAttr(ds, "packages.1.can_uninstall", "false"),
				resource.TestCheckResourceAttr(ds, "packages.1.startable", "false"),
				resource.TestCheckResourceAttr(ds, "packages.1.running", "true"),
				resource.TestCheckNoResourceAttr(ds, "packages.1.volume"),
				resource.TestCheckResourceAttr(ds, "packages.2.name", "PDFViewer"),
				resource.TestCheckResourceAttr(ds, "packages.2.display_name", "PDF Viewer"),
				resource.TestCheckResourceAttr(ds, "packages.2.version", "1.3.1-1233"),
				resource.TestCheckResourceAttr(ds, "packages.2.status", "stop"),
				resource.TestCheckResourceAttr(ds, "packages.2.running", "false"),
				resource.TestCheckResourceAttr(ds, "packages.2.volume", "/volume1"),
				resource.TestCheckResourceAttr(ds, "packages.2.beta", "false"),
				resource.TestCheckResourceAttr(ds, "packages.2.auto_update", "false"),
				resource.TestCheckResourceAttr(ds, "packages.2.auto_update_important", "false"),
				resource.TestCheckResourceAttr(ds, "packages.3.name", "TextEditor"),
			),
		}},
	})
}

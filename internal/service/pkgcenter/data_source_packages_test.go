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

func TestPackageCatalogDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	const ds = "data.synology_package_catalog.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `data "synology_package_catalog" "all" {}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "packages.#", "12"),
					resource.TestCheckResourceAttr(ds, "packages.0.name", "Contacts"),
					resource.TestCheckResourceAttr(ds, "packages.0.depends_on.#", "2"),
					resource.TestCheckResourceAttr(ds, "packages.0.depends_on.0", "Node.js_v22"),
					resource.TestCheckResourceAttr(ds, "packages.0.depends_on.1", "SynologyApplicationService"),
					resource.TestCheckResourceAttr(ds, "packages.1.name", "ContainerManager"),
					resource.TestCheckResourceAttr(ds, "packages.7.name", "PDFViewer"),
					resource.TestCheckResourceAttr(ds, "packages.7.display_name", "PDF Viewer"),
					resource.TestCheckResourceAttr(ds, "packages.7.version", "1.3.1-1233"),
					resource.TestCheckResourceAttr(ds, "packages.7.size", "768989"),
					resource.TestCheckResourceAttr(ds, "packages.7.quick_install", "true"),
					resource.TestCheckResourceAttr(ds, "packages.7.paid", "false"),
					resource.TestCheckResourceAttr(ds, "packages.7.beta", "false"),
					resource.TestCheckResourceAttr(ds, "packages.7.conflicts_with.#", "1"),
					resource.TestCheckResourceAttr(ds, "packages.7.conflicts_with.0", "DocumentViewer"),
					resource.TestCheckResourceAttr(ds, "packages.7.depends_on.#", "0"),
					resource.TestCheckResourceAttr(ds, "packages.8.name", "PaidPackage"),
					resource.TestCheckResourceAttr(ds, "packages.8.paid", "true"),
					resource.TestCheckResourceAttr(ds, "packages.11.name", "WizardPackage"),
					resource.TestCheckResourceAttr(ds, "packages.11.quick_install", "false"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `data "synology_package_catalog" "all" {
  beta = true
}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "beta", "true"),
					resource.TestCheckResourceAttr(ds, "packages.#", "0"),
				),
			},
		},
	})
}

func TestPackageEulaDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
data "synology_package_eula" "none" {
  name = "PDFViewer"
}

data "synology_package_eula" "licensed" {
  name = "EulaPackage"
}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_package_eula.none", "has_eula", "false"),
				resource.TestCheckResourceAttr("data.synology_package_eula.none", "content", ""),
				resource.TestCheckResourceAttr("data.synology_package_eula.none", "content_hash", ""),
				resource.TestCheckResourceAttr("data.synology_package_eula.licensed", "has_eula", "true"),
				resource.TestCheckResourceAttr("data.synology_package_eula.licensed", "content", "Licence text."),
				resource.TestCheckResourceAttr("data.synology_package_eula.licensed", "content_hash", "0123456789abcdef"),
			),
		}},
	})
}

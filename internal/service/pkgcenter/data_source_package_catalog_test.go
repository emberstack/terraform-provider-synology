package pkgcenter_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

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
					resource.TestCheckResourceAttr(ds, "packages.#", "13"),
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
					resource.TestCheckNoResourceAttr(ds, "packages.8.install_type"),
					resource.TestCheckResourceAttr(ds, "packages.10.name", "SystemPackage"),
					resource.TestCheckResourceAttr(ds, "packages.10.install_type", "system"),
					resource.TestCheckResourceAttr(ds, "packages.12.name", "WizardPackage"),
					resource.TestCheckResourceAttr(ds, "packages.12.quick_install", "false"),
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

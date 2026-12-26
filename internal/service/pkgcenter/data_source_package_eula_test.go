package pkgcenter_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestPackageEULADataSource(t *testing.T) {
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

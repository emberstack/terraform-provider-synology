package certificate_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestCertificateDataSources(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + `
data "synology_certificates" "all" {
  depends_on = [synology_certificate.test]
}

data "synology_certificate" "by_domain" {
  domain     = "x.tfacc-a.example.com"
  depends_on = [synology_certificate.test]
}

data "synology_certificate" "by_id" {
  id = synology_certificate.test.id
}

data "synology_certificate" "default" {
  description = ""
  depends_on  = [synology_certificate.test]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_certificates.all", "certificates.#", "2"),
					resource.TestCheckResourceAttr("data.synology_certificates.all", "certificates.0.is_default", "true"),
					resource.TestCheckResourceAttr("data.synology_certificates.all", "certificates.0.services.#", "3"),
					resource.TestCheckResourceAttr("data.synology_certificates.all", "certificates.1.description", "tfacc-cert"),
					resource.TestCheckResourceAttrPair("data.synology_certificate.by_domain", "id", certAddr, "id"),
					resource.TestCheckResourceAttr("data.synology_certificate.by_id", "common_name", "tfacc-a.example.com"),
					resource.TestCheckResourceAttr("data.synology_certificate.default", "is_default", "true"),
				),
			},
			{
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + `
data "synology_certificate" "none" {
  domain     = "a.b.tfacc-a.example.com"
  depends_on = [synology_certificate.test]
}
`,
				ExpectError: spaced("0 certificates match domain a.b.tfacc-a.example.com"),
			},
			{
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + `
data "synology_certificate" "two" {
  id          = "x"
  description = "y"
}
`,
				ExpectError: spaced("Set exactly one of id, description and domain."),
			},
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
		},
	})
}

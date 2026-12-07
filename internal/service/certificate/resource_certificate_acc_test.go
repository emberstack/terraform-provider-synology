package certificate_test

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accCertConfig is a tfacc- certificate with the material of tc, generated
// by the test: no key is stored anywhere.
func accCertConfig(description string, tc acctest.TestCertificate, version int, extra string) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_certificate" "test" {
  description            = %q
  certificate_pem        = %q
  private_key_wo         = %q
  private_key_wo_version = %d
%s}
`, description, tc.Cert, tc.Key, version, extra))
}

// The certificate is never the default and never serves DSM's own web
// service, so DSM's HTTPS port keeps its certificate throughout.
func TestAccCertificate(t *testing.T) {
	_, token := acctest.Setup(t, acctest.Certificates)

	host := "tfacc-" + token + ".example.com"
	a := acctest.NewTestCertificate(t, host)
	b := acctest.NewTestCertificate(t, "b-"+host)
	desc := "tfacc-" + token

	var id string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accCertConfig(desc, a, 1, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "common_name", host),
					resource.TestCheckResourceAttr(certAddr, "issuer_common_name", host),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.#", "2"),
					resource.TestCheckResourceAttr(certAddr, "not_after", a.NotAfter.Format(time.RFC3339)),
					resource.TestCheckResourceAttr(certAddr, "is_default", "false"),
					resource.TestCheckResourceAttr(certAddr, "services.#", "0"),
					func(s *terraform.State) error {
						id = s.RootModule().Resources[certAddr].Primary.ID
						return nil
					},
				),
			},
			{
				Config: accCertConfig(desc+"-2", a, 1, ""),
				Check:  resource.TestCheckResourceAttr(certAddr, "description", desc+"-2"),
			},
			{
				// New material and key: imported into the same certificate.
				Config: accCertConfig(desc+"-2", b, 2, "  deletion_protection = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "common_name", "b-"+host),
					func(s *terraform.State) error {
						if got := s.RootModule().Resources[certAddr].Primary.ID; got != id {
							return fmt.Errorf("the rotation changed the id from %s to %s", id, got)
						}

						return nil
					},
				),
			},
			{Config: accCertConfig(desc+"-2", b, 2, "  deletion_protection = false\n"), PlanOnly: true},
			{
				ResourceName:            certAddr,
				ImportState:             true,
				ImportStateIdFunc:       idOf(certAddr),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"certificate_pem", "private_key_wo_version", "deletion_protection"},
			},
		},
	})
}

// A tfacc- reverse proxy rule's service is bound to a tfacc- certificate and
// moved back by one destroy of all three.
func TestAccCertificateServiceBinding(t *testing.T) {
	_, token := acctest.Setup(t, acctest.Certificates, acctest.ReverseProxyRules)

	host := "tfacc-" + token + ".example.com"
	a := acctest.NewTestCertificate(t, host)

	config := func(binding string) string {
		return accCertConfig("tfacc-"+token, a, 1, "  deletion_protection = false\n") + fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-%[1]s"
  source      = { protocol = "https", hostname = %[2]q, port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
}
`, token, host) + binding
	}

	bound := `
resource "synology_certificate_service_binding" "test" {
  subscriber     = "ReverseProxy"
  service        = synology_appportal_reverse_proxy.test.id
  certificate_id = synology_certificate.test.id
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(bound),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(bindingAddr, "certificate_id", certAddr, "id"),
					resource.TestCheckResourceAttr(bindingAddr, "display_name", host),
					resource.TestCheckResourceAttrSet(bindingAddr, "original_certificate_id"),
				),
			},
			{
				Config: config(bound),
				Check:  resource.TestCheckResourceAttr(certAddr, "services.#", "1"),
			},
			{
				ResourceName:            bindingAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(s *terraform.State) (string, error) { return s.RootModule().Resources[bindingAddr].Primary.ID, nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"original_certificate_id"},
			},
			{
				ResourceName:    bindingAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// DSM's own web service is refused before anything is sent.
func TestAccCertificateRefusals(t *testing.T) {
	acctest.PreCheck(t)

	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_certificates" "all" {}

resource "synology_certificate_service_binding" "test" {
  subscriber     = "system"
  service        = "default"
  certificate_id = [for c in data.synology_certificates.all.certificates : c.id if c.is_default][0]
}
`),
			PlanOnly:    true,
			ExpectError: spaced("system/default is DSM's own web interface"),
		}},
	})
}

func TestAccCertificatesDataSource(t *testing.T) {
	acctest.PreCheck(t)

	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_certificates" "all" {}

data "synology_certificate" "default" {
  id = [for c in data.synology_certificates.all.certificates : c.id if c.is_default][0]
}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_certificates.all", "certificates.0.id"),
				resource.TestCheckResourceAttr("data.synology_certificate.default", "is_default", "true"),
				resource.TestCheckResourceAttrSet("data.synology_certificate.default", "services.#"),
			),
		}},
	})
}

// DSM lists IP addresses among a certificate's subject alternative names, in
// the certificate's order, and leaves e-mail addresses out: a certificate
// whose names start with an IP address and hold an e-mail address reads back
// as configured, and the next plan imports nothing.
func TestAccCertificateIPAndEmailNames(t *testing.T) {
	_, token := acctest.Setup(t, acctest.Certificates)

	host := "tfacc-" + token + ".example.com"
	a := acctest.NewTestCertificateOrdered(t, host, net.ParseIP("192.0.2.10"), host, "tfacc@example.com", net.ParseIP("2001:db8::1"), "*."+host)
	config := accCertConfig("tfacc-"+token, a, 1, "  deletion_protection = false\n")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.#", "4"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.0", "192.0.2.10"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.2", "2001:db8::1"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

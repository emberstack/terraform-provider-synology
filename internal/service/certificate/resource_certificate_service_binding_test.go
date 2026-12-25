package certificate_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const bindingAddr = "synology_certificate_service_binding.test"

// bindingConfig is a certificate, a reverse proxy rule and, with binding, the
// rule's service bound to the certificate.
func bindingConfig(f *dsmfake.Fake, tc acctest.TestCertificate, binding string) string {
	return certConfig(f, "tfacc-cert", tc, 1, "  deletion_protection = false\n") + `
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "tfacc-a.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
}
` + binding
}

// ruleOnly is bindingConfig's reverse proxy rule alone.
func ruleOnly(f *dsmfake.Fake) string {
	return acctest.FakeConfig(f, `
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "tfacc-a.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
}
`)
}

const binding = `
resource "synology_certificate_service_binding" "test" {
  subscriber     = "ReverseProxy"
  service        = synology_appportal_reverse_proxy.test.id
  certificate_id = synology_certificate.test.id
%s}
`

func ruleUUID(f *dsmfake.Fake) string {
	rules := f.ReverseProxyRules()
	if len(rules) != 1 {
		return ""
	}

	return rules[0]["UUID"].(string)
}

func boundTo(f *dsmfake.Fake, want func(s *terraform.State) string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if got, w := f.CertificateOf("ReverseProxy", ruleUUID(f)), want(s); got != w {
			return fmt.Errorf("the rule's service is on %s, want %s", got, w)
		}

		return nil
	}
}

func ourCert(s *terraform.State) string { return s.RootModule().Resources[certAddr].Primary.ID }

func TestCertificateServiceBindingLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// One destroy removes the binding, then the certificate it frees.
		CheckDestroy: certCount(f, 1),
		Steps: []resource.TestStep{
			{
				Config: bindingConfig(f, a, fmt.Sprintf(binding, "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bindingAddr, "original_certificate_id", dsmfake.DefaultCertificateID),
					resource.TestCheckResourceAttr(bindingAddr, "display_name", "tfacc-a.example.com"),
					resource.TestCheckResourceAttr(bindingAddr, "restore_on_destroy", "true"),
					resource.TestCheckResourceAttrPair(bindingAddr, "certificate_id", certAddr, "id"),
					boundTo(f, ourCert),
				),
			},
			{
				// The certificate lists the service on refresh.
				Config: bindingConfig(f, a, fmt.Sprintf(binding, "")),
				Check:  resource.TestCheckResourceAttr(certAddr, "services.0.subscriber", "ReverseProxy"),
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
			{
				// Removing the binding moves the service back.
				Config: bindingConfig(f, a, ""),
				Check:  boundTo(f, func(*terraform.State) string { return dsmfake.DefaultCertificateID }),
			},
		},
	})
}

// A write that restarts DSM's web server is followed by a wait until DSM
// answers again: the list that fails meanwhile is retried.
func TestCertificateServiceBindingRestart(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	before := 0

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: bindingConfig(f, a, "")},
			{
				PreConfig: func() {
					f.RestartWebServerOnce()
					before = f.Calls("SYNO.Core.Certificate.CRT.list")
				},
				Config: bindingConfig(f, a, fmt.Sprintf(binding, "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					boundTo(f, ourCert),
					func(*terraform.State) error {
						// Plan, the write's list, the failed list, the
						// retry and the read-back at least.
						if n := f.Calls("SYNO.Core.Certificate.CRT.list") - before; n < 4 {
							return fmt.Errorf("%d lists after the write; want the failed one retried", n)
						}

						return nil
					},
				),
			},
		},
	})
}

// With restore_on_destroy = false the service stays, so its certificate
// cannot be deleted until it is bound elsewhere.
func TestCertificateServiceBindingKept(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: bindingConfig(f, a, fmt.Sprintf(binding, "  restore_on_destroy = false\n"))},
			{
				// The rule stays: deleted in the same apply, it could go
				// before the certificate and take its service along.
				Config:      ruleOnly(f),
				ExpectError: spaced("serves tfacc-a.example.com (ReverseProxy/"),
			},
			{
				// Rebound in DSM: the destroy completes.
				PreConfig: func() { f.BindCertificate("ReverseProxy", ruleUUID(f), dsmfake.DefaultCertificateID) },
				Config:    ruleOnly(f),
				Check:     certCount(f, 1),
			},
		},
	})
}

func TestCertificateServiceBindingRefusals(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ body, want string }{
		"unknown service": {`
  subscriber     = "ReverseProxy"
  service        = "00000000-0000-0000-0000-000000000000"
  certificate_id = "` + dsmfake.DefaultCertificateID + `"
`, "DSM lists no service ReverseProxy/00000000-0000-0000-0000-000000000000. Services it offers: kmip/kmip, smbftpd/ftpd, system/default."},
		"unknown certificate": {`
  subscriber     = "smbftpd"
  service        = "ftpd"
  certificate_id = "NoSuch"
`, "DSM lists no certificate NoSuch."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      acctest.FakeConfig(f, "resource \"synology_certificate_service_binding\" \"test\" {\n"+tc.body+"}\n"),
					PlanOnly:    true,
					ExpectError: spaced(tc.want),
				}},
			})

			if n := f.Calls("SYNO.Core.Certificate.Service.set"); n != 0 {
				t.Errorf("%d Service.set calls after a refused plan", n)
			}
		})
	}
}

// DSM's own web service is bound like any other; DSM restarts its web server
// for it, and the provider waits. Destroying the binding moves it back.
func TestCertificateServiceBindingDSMWeb(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	web := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + `
resource "synology_certificate_service_binding" "test" {
  subscriber     = "system"
  service        = "default"
  certificate_id = synology_certificate.test.id
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             certCount(f, 1),
		Steps: []resource.TestStep{
			{
				PreConfig: f.RestartWebServerOnce,
				Config:    web,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bindingAddr, "original_certificate_id", dsmfake.DefaultCertificateID),
					resource.TestCheckResourceAttrPair(bindingAddr, "certificate_id", certAddr, "id"),
					func(s *terraform.State) error {
						if got, want := f.CertificateOf("system", "default"), ourCert(s); got != want {
							return fmt.Errorf("system/default is on %s, want %s", got, want)
						}

						return nil
					},
				),
			},
			{
				ResourceName:            bindingAddr,
				ImportState:             true,
				ImportStateId:           "system/default",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"original_certificate_id"},
			},
			{
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n"),
				Check: func(*terraform.State) error {
					if got := f.CertificateOf("system", "default"); got != dsmfake.DefaultCertificateID {
						return fmt.Errorf("system/default stayed on %s after the binding was destroyed", got)
					}

					return nil
				},
			},
		},
	})
}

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

// A binding created while its service already sits on the configured
// certificate has nothing to restore it to but the default certificate:
// destroying the binding together with its certificate completes.
func TestCertificateServiceBindingOriginalIsOwnCertificate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: bindingConfig(f, a, "")},
			{
				// Someone bound the rule to the certificate in DSM before
				// Terraform managed the binding.
				PreConfig: func() {
					for _, id := range f.CertificateIDs() {
						if id != dsmfake.DefaultCertificateID {
							f.BindCertificate("ReverseProxy", ruleUUID(f), id)
						}
					}
				},
				Config: bindingConfig(f, a, fmt.Sprintf(binding, "")),
				Check:  resource.TestCheckResourceAttrPair(bindingAddr, "original_certificate_id", certAddr, "id"),
			},
			{
				// The binding and its certificate go in one apply; the
				// service moves to the default certificate.
				Config: ruleOnly(f),
				Check: resource.ComposeAggregateTestCheckFunc(
					certCount(f, 1),
					boundTo(f, func(*terraform.State) string { return dsmfake.DefaultCertificateID }),
				),
			},
		},
	})
}

// display_name is the rule's source host: a new host for the rule and a
// binding change in the same apply plan it unknown, and save DSM's new one.
func TestCertificateServiceBindingDisplayNameFollowsRuleHost(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	config := func(host, restore string) string {
		return certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = %q, port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
}
`, host) + fmt.Sprintf(binding, restore)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("tfacc-a.example.com", "")},
			{
				Config: config("tfacc-b.example.com", "  restore_on_destroy = false\n"),
				Check:  resource.TestCheckResourceAttr(bindingAddr, "display_name", "tfacc-b.example.com"),
			},
			{Config: config("tfacc-b.example.com", "  restore_on_destroy = false\n"), PlanOnly: true},
			// Restored on destroy, so the certificate can go too.
			{Config: config("tfacc-b.example.com", "")},
		},
	})
}

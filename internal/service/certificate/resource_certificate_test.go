package certificate_test

import (
	"fmt"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const certAddr = "synology_certificate.test"

func spaced(s string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(s), " ", `\s+`))
}

// certConfig is a synology_certificate with the material of tc.
func certConfig(f *dsmfake.Fake, description string, tc acctest.TestCertificate, version int, extra string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_certificate" "test" {
  description            = %q
  certificate_pem        = %q
  private_key_wo         = %q
  private_key_wo_version = %d
%s}
`, description, tc.Cert, tc.Key, version, extra))
}

func certCount(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := len(f.CertificateIDs()); got != want {
			return fmt.Errorf("DSM holds %d certificates, want %d", got, want)
		}

		return nil
	}
}

func idOf(addr string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) { return s.RootModule().Resources[addr].Primary.ID, nil }
}

func TestCertificateLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")

	var id string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             certCount(f, 1),
		Steps: []resource.TestStep{
			{
				Config: certConfig(f, "tfacc-cert", a, 1, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-a.example.com"),
					resource.TestCheckResourceAttr(certAddr, "issuer_common_name", "tfacc-a.example.com"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.#", "2"),
					resource.TestCheckResourceAttr(certAddr, "not_after", a.NotAfter.Format("2006-01-02T15:04:05Z")),
					resource.TestCheckResourceAttr(certAddr, "is_default", "false"),
					resource.TestCheckResourceAttr(certAddr, "services.#", "0"),
					resource.TestCheckResourceAttr(certAddr, "deletion_protection", "true"),
					resource.TestCheckNoResourceAttr(certAddr, "private_key_wo"),
					func(s *terraform.State) error {
						id = s.RootModule().Resources[certAddr].Primary.ID
						if desc, ok := f.CertificateDescription(id); !ok || desc != "tfacc-cert" {
							return fmt.Errorf("DSM certificate %s: %q, %v", id, desc, ok)
						}

						return nil
					},
					certCount(f, 2),
				),
			},
			{
				// A description alone is set, not imported again.
				Config: certConfig(f, "tfacc-cert-2", a, 1, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "description", "tfacc-cert-2"),
					func(*terraform.State) error {
						if n := f.Calls("SYNO.Core.Certificate.import"); n != 1 {
							return fmt.Errorf("%d imports, want 1", n)
						}

						return nil
					},
				),
			},
			{
				// New material with a new key version: imported into the same
				// certificate.
				Config: certConfig(f, "tfacc-cert-2", b, 2, "  deletion_protection = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-b.example.com"),
					func(s *terraform.State) error {
						if got := s.RootModule().Resources[certAddr].Primary.ID; got != id || f.CertificateCommonName(id) != "tfacc-b.example.com" {
							return fmt.Errorf("after the rotation, id %s (was %s), DSM common name %s", got, id, f.CertificateCommonName(id))
						}

						return nil
					},
					certCount(f, 2),
				),
			},
			{
				Config:   certConfig(f, "tfacc-cert-2", b, 2, "  deletion_protection = false\n"),
				PlanOnly: true,
			},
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

// An imported certificate has no PEM in state; a configuration whose PEM DSM
// shows plans an update that writes nothing.
func TestCertificateImportedThenManaged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
			{
				// Forget it, then import it again.
				Config: acctest.FakeConfig(f, `
removed {
  from = synology_certificate.test
  lifecycle { destroy = false }
}
`),
			},
			{
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + `
import {
  to       = synology_certificate.test
  identity = { id = "Crt001" }
}
`,
				Check: func(*terraform.State) error {
					if n := f.Calls("SYNO.Core.Certificate.import"); n != 1 {
						return fmt.Errorf("%d imports into DSM; adopting an import must not import again", n)
					}

					return nil
				},
			},
		},
	})
}

func TestCertificateRefusals(t *testing.T) {
	t.Parallel()

	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")

	t.Run("new material without a new version", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{
				{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
				{Config: certConfig(f, "tfacc-cert", b, 1, "  deletion_protection = false\n"), PlanOnly: true, ExpectError: spaced("New material needs the private key")},
			},
		})
	})

	t.Run("deletion protection", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{
				{Config: certConfig(f, "tfacc-cert", a, 1, "")},
				{Config: acctest.FakeConfig(f, ""), ExpectError: spaced("Deletion protection is on")},
				{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
			},
		})
	})

	t.Run("taken description", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{
				{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
				{
					Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + fmt.Sprintf(`
resource "synology_certificate" "other" {
  description            = "tfacc-cert"
  certificate_pem        = %q
  private_key_wo         = %q
  private_key_wo_version = 1
}
`, b.Cert, b.Key),
					ExpectError: spaced(`already has a certificate described "tfacc-cert"`),
				},
			},
		})
	})

	for name, tc := range map[string]struct {
		config func(f *dsmfake.Fake) string
		want   string
	}{
		"mismatched key": {func(f *dsmfake.Fake) string {
			return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_certificate" "test" {
  description            = "tfacc-cert"
  certificate_pem        = %q
  private_key_wo         = %q
  private_key_wo_version = 1
}
`, a.Cert, b.Key))
		}, "private_key_wo does not match certificate_pem"},
		"missing key": {func(f *dsmfake.Fake) string {
			return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_certificate\" \"test\" {\n  description = \"tfacc-cert\"\n  certificate_pem = %q\n}\n", a.Cert))
		}, "set private_key_wo and private_key_wo_version"},
		"two certificates": {func(f *dsmfake.Fake) string {
			return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_certificate\" \"test\" {\n  description = \"tfacc-cert\"\n  certificate_pem = %q\n  private_key_wo = %q\n  private_key_wo_version = 1\n}\n",
				string(a.Cert)+string(b.Cert), a.Key))
		}, "holds more than one certificate"},
		"key without version": {func(f *dsmfake.Fake) string {
			return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_certificate\" \"test\" {\n  description = \"tfacc-cert\"\n  certificate_pem = %q\n  private_key_wo = %q\n}\n", a.Cert, a.Key))
		}, "Missing private_key_wo_version"},
		"not a key": {func(f *dsmfake.Fake) string {
			return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_certificate\" \"test\" {\n  description = \"tfacc-cert\"\n  certificate_pem = %q\n  private_key_wo = \"secret-text\"\n  private_key_wo_version = 1\n}\n", a.Cert))
		}, "private_key_wo is not a PEM private key"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: tc.config(f), PlanOnly: true, ExpectError: spaced(tc.want)}},
			})

			if n := f.Calls("SYNO.Core.Certificate.import"); n != 0 {
				t.Errorf("%d imports after a refused plan", n)
			}
		})
	}
}

// DSM's default certificate takes new material and a new name like any other,
// and keeps being the default: both writes send as_default, as DSM's editor
// does.
func TestCertificateDefaultKeptDefault(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
			{
				// DSM makes it the default outside Terraform; new material
				// goes into it.
				PreConfig: func() { f.MakeDefaultCertificate("Crt001") },
				Config:    certConfig(f, "tfacc-cert", b, 2, "  deletion_protection = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_certificate.test", "id", "Crt001"),
					resource.TestCheckResourceAttr("synology_certificate.test", "is_default", "true"),
					resource.TestCheckResourceAttr("synology_certificate.test", "common_name", "tfacc-b.example.com"),
					func(*terraform.State) error {
						if !f.LastAsDefault("SYNO.Core.Certificate.import") {
							return fmt.Errorf("the import into the default certificate did not send as_default")
						}

						return nil
					},
				),
			},
			{
				Config: certConfig(f, "tfacc-cert-2", b, 2, "  deletion_protection = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_certificate.test", "description", "tfacc-cert-2"),
					func(*terraform.State) error {
						if !f.LastAsDefault("SYNO.Core.Certificate.CRT.set") {
							return fmt.Errorf("the rename of the default certificate did not send as_default")
						}

						return nil
					},
				),
			},
			{
				// Back as it was, for the destroy: the default certificate
				// serves every unbound service.
				PreConfig: func() { f.MakeDefaultCertificate(dsmfake.DefaultCertificateID) },
				Config:    certConfig(f, "tfacc-cert-2", b, 2, "  deletion_protection = false\n"),
			},
		},
	})
}

// A certificate serving DSM's own web interface takes new material; it is not
// the default, so as_default is not sent.
func TestCertificateServingDSMReplaced(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
			{
				PreConfig: func() { f.BindCertificate("system", "default", "Crt001") },
				Config:    certConfig(f, "tfacc-cert", b, 2, "  deletion_protection = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_certificate.test", "common_name", "tfacc-b.example.com"),
					func(*terraform.State) error {
						if f.LastAsDefault("SYNO.Core.Certificate.import") {
							return fmt.Errorf("the import sent as_default for a certificate that is not the default")
						}

						if got := f.CertificateOf("system", "default"); got != "Crt001" {
							return fmt.Errorf("system/default moved to %s", got)
						}

						return nil
					},
				),
			},
			{
				// Back on the default certificate, for the destroy.
				PreConfig: func() { f.BindCertificate("system", "default", dsmfake.DefaultCertificateID) },
				Config:    certConfig(f, "tfacc-cert", b, 2, "  deletion_protection = false\n"),
			},
		},
	})
}

// A certificate still serving a service is not deleted: DSM would move the
// service to its default certificate.
func TestCertificateBoundRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					f.BindCertificate("smbftpd", "ftpd", s.RootModule().Resources[certAddr].Primary.ID)
					return nil
				},
			},
			{Config: acctest.FakeConfig(f, ""), ExpectError: spaced("serves FTPS (smbftpd/ftpd)")},
			{
				PreConfig: func() { f.BindCertificate("smbftpd", "ftpd", dsmfake.DefaultCertificateID) },
				Config:    acctest.FakeConfig(f, ""),
				Check:     certCount(f, 1),
			},
		},
	})
}

// An import whose reply is lost is found by its description and identity,
// saved as tainted, and never sent again.
func TestCertificateLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	f.FailAfterOnce("SYNO.Core.Certificate.import", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n"), ExpectError: spaced("created, but the reply was lost")},
			{
				// Tainted: replaced.
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})
}

// Material replaced in DSM no longer matches the configuration: the plan
// needs a new key version to import it again.
func TestCertificateRemovedOutside(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					for _, id := range f.CertificateIDs() {
						if id != dsmfake.DefaultCertificateID {
							f.RemoveCertificate(id)
						}
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionCreate)},
				},
				Check: certCount(f, 2),
			},
		},
	})
}

// A chain: the intermediates travel with every import, and a change of them
// alone needs a new key version.
func TestCertificateChain(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c := acctest.NewTestChain(t, "tfacc-c.example.com")
	other := acctest.NewTestChain(t, "tfacc-d.example.com")

	config := func(intermediate []byte, version int) string {
		return certConfig(f, "tfacc-cert", c, version, fmt.Sprintf("  intermediate_pem = %q\n  deletion_protection = false\n", intermediate))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(c.Intermediate, 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "issuer_common_name", "tfacc-c.example.com CA"),
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-c.example.com"),
				),
			},
			{Config: config(c.Intermediate, 1), PlanOnly: true},
			{Config: config(other.Intermediate, 1), PlanOnly: true, ExpectError: spaced("New material needs the private key")},
			{
				// DSM refuses an intermediate that did not sign the
				// certificate.
				Config:      config(other.Intermediate, 2),
				ExpectError: spaced("the certificate does not verify against the intermediate certificates"),
			},
			{Config: config(c.Intermediate, 3)},
		},
	})
}

// An import that only adds intermediates, whose reply is lost, cannot be
// confirmed by reading DSM back: the leaf's names and dates were the same
// before. It is an error, and state keeps the prior version, so the next
// apply imports again, whether or not DSM took it.
func TestCertificateLostReplyOfAChainChange(t *testing.T) {
	t.Parallel()

	for label, fail := range map[string]func(*dsmfake.Fake){
		"not applied": func(f *dsmfake.Fake) { f.FailOnce("SYNO.Core.Certificate.import", 100) },
		"applied":     func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.Core.Certificate.import", 100) },
	} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			c := acctest.NewTestChain(t, "tfacc-c.example.com")

			without := certConfig(f, "tfacc-cert", c, 1, "  deletion_protection = false\n")
			with := certConfig(f, "tfacc-cert", c, 2, fmt.Sprintf("  intermediate_pem = %q\n  deletion_protection = false\n", c.Intermediate))

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: without},
					{
						PreConfig:   func() { fail(f) },
						Config:      with,
						ExpectError: spaced("The import may not have taken"),
					},
					{
						// The plan sends the chain again.
						Config: with, PlanOnly: true, ExpectNonEmptyPlan: true,
					},
					{
						Config: with,
						Check:  resource.TestCheckResourceAttr(certAddr, "private_key_wo_version", "2"),
					},
				},
			})

			if n := f.Calls("SYNO.Core.Certificate.import"); n != 3 {
				t.Errorf("%d imports, want 3: one ok, one lost, one again", n)
			}
		})
	}
}

// DSM lists a certificate's IP addresses among its subject alternative
// names, and leaves its e-mail addresses out: a certificate with both reads
// back as configured, with no import planned again.
func TestCertificateIPAndEmailNames(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificateNames(t, "tfacc-a.example.com", []net.IP{net.ParseIP("192.0.2.10"), net.ParseIP("2001:db8::1")}, []string{"tfacc@example.com"})
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.#", "4"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.2", "192.0.2.10"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.3", "2001:db8::1"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// DSM lists a certificate's names in the certificate's own order, here an IP
// address first: the plan and the saved state agree, and the next plan is
// empty.
func TestCertificateIPAddressFirst(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificateOrdered(t, "tfacc-o.example.com", net.ParseIP("192.0.2.10"), "tfacc-o.example.com", "tfacc@example.com", net.ParseIP("2001:db8::1"))
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.#", "3"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.0", "192.0.2.10"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.1", "tfacc-o.example.com"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// A DSM that lists a certificate's names in another order (here DNS names
// first, which DSM 7.4.1 does not do) lists the same names: state keeps the
// certificate's own order, and the next plan is empty.
func TestCertificateNamesListedInAnotherOrder(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ListNamesDNSFirst()

	a := acctest.NewTestCertificateOrdered(t, "tfacc-o.example.com", net.ParseIP("192.0.2.10"), "tfacc-o.example.com", net.ParseIP("2001:db8::1"))
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.#", "3"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.0", "192.0.2.10"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.1", "tfacc-o.example.com"),
					resource.TestCheckResourceAttr(certAddr, "subject_alternative_names.2", "2001:db8::1"),
				),
			},
			{RefreshState: true},
			{Config: config, PlanOnly: true},
		},
	})
}

// Two certificates with one description, created in the same apply: the
// fake holds the first one's list until the other has had its chance to
// list too. One is created; the other is refused.
func TestCertificateParallelCreateSameDescription(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")

	listed := make(chan struct{})

	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + fmt.Sprintf(`
resource "synology_certificate" "second" {
  description            = "tfacc-cert"
  certificate_pem        = %q
  private_key_wo         = %q
  private_key_wo_version = 1
  deletion_protection    = false
}
`, b.Cert, b.Key)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.AfterCertificateOnce("SYNO.Core.Certificate.CRT.list", func() {
						f.AfterCertificateOnce("SYNO.Core.Certificate.CRT.list", func() { close(listed) })

						select {
						case <-listed:
						case <-time.After(2 * time.Second):
						}
					})
				},
				Config:      config,
				ExpectError: spaced("Certificate description is taken"),
			},
			{
				// Either resource may have won the description: the second
				// takes another one before the first is created or kept.
				PreConfig: func() {
					if n := len(f.CertificateIDs()); n != 2 {
						t.Errorf("DSM holds %d certificates, want the default and one tfacc-cert", n)
					}
				},
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n  depends_on          = [synology_certificate.second]\n") +
					fmt.Sprintf(`
resource "synology_certificate" "second" {
  description            = "tfacc-cert-2"
  certificate_pem        = %q
  private_key_wo         = %q
  private_key_wo_version = 1
  deletion_protection    = false
}
`, b.Cert, b.Key),
				Check: certCount(f, 3),
			},
		},
	})
}

package certificate_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	certAddr   = "synology_certificate.test"
	secondAddr = "synology_certificate.second"
)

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

// keylessConfig is certConfig, with deletion protection off, without the key.
func keylessConfig(f *dsmfake.Fake, description string, tc acctest.TestCertificate, version int) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_certificate" "test" {
  description            = %q
  certificate_pem        = %q
  private_key_wo_version = %d
  deletion_protection    = false
}
`, description, tc.Cert, version))
}

// secondCertificate is another synology_certificate, for the same
// configuration as certConfig's.
func secondCertificate(description string, tc acctest.TestCertificate) string {
	return fmt.Sprintf(`
resource "synology_certificate" "second" {
  description            = %q
  certificate_pem        = %q
  private_key_wo         = %q
  private_key_wo_version = 1
  deletion_protection    = false
}
`, description, tc.Cert, tc.Key)
}

func certCount(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := len(f.CertificateIDs()); got != want {
			return fmt.Errorf("DSM holds %d certificates, want %d", got, want)
		}

		return nil
	}
}

// importCount checks how many imports DSM was sent, refused ones included.
func importCount(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls("SYNO.Core.Certificate.import"); got != want {
			return fmt.Errorf("%d imports, want %d", got, want)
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
				// A description alone is set, not imported again, and what the
				// certificate says stays known in the plan.
				Config: certConfig(f, "tfacc-cert-2", a, 1, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(certAddr, tfjsonpath.New("not_after"), knownvalue.StringExact(a.NotAfter.Format("2006-01-02T15:04:05Z"))),
						plancheck.ExpectKnownValue(certAddr, tfjsonpath.New("common_name"), knownvalue.StringExact("tfacc-a.example.com")),
						plancheck.ExpectKnownValue(certAddr, tfjsonpath.New("signature_algorithm"), knownvalue.NotNull()),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "description", "tfacc-cert-2"),
					importCount(f, 1),
				),
			},
			{
				// New material, as from a renewal, imported into the same
				// certificate without a new key version.
				Config: certConfig(f, "tfacc-cert-2", b, 1, "  deletion_protection = false\n"),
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
				Config:   certConfig(f, "tfacc-cert-2", b, 1, "  deletion_protection = false\n"),
				PlanOnly: true,
			},
			{
				// A new key version alone imports the same material again.
				Config: certConfig(f, "tfacc-cert-2", b, 2, "  deletion_protection = false\n"),
				Check:  importCount(f, 3),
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

	t.Run("new material without the key", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{
				{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")},
				{Config: keylessConfig(f, "tfacc-cert", b, 1), PlanOnly: true, ExpectError: spaced("takes one only with its key: set private_key_wo")},
				{Config: keylessConfig(f, "tfacc-cert", a, 2), PlanOnly: true, ExpectError: spaced("takes one only with its key: set private_key_wo")},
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

const setMethod = "SYNO.Core.Certificate.CRT.set"

// defaultIs checks which certificate is DSM's default: the one in state at
// addr, or, with addr empty, the one DSM started with.
func defaultIs(f *dsmfake.Fake, addr string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		want := dsmfake.DefaultCertificateID
		if addr != "" {
			want = s.RootModule().Resources[addr].Primary.ID
		}

		if got := f.CurrentDefaultCertificate(); got != want {
			return fmt.Errorf("DSM's default certificate is %s, want %s", got, want)
		}

		return nil
	}
}

// is_default = true makes a new certificate the default, which moves no
// service, and does so again when the default moved in DSM. Unset, the
// attribute only reads what DSM has.
func TestCertificateMadeDefault(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n  is_default = true\n")
	unset := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")
	backToOriginal := func() { f.MakeDefaultCertificate(dsmfake.DefaultCertificateID) }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             certCount(f, 1),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "is_default", "true"),
					resource.TestCheckResourceAttr(certAddr, "services.#", "0"),
					defaultIs(f, certAddr),
					importCount(f, 1),
					func(*terraform.State) error {
						if got := f.CertificateOf("system", "default"); got != dsmfake.DefaultCertificateID {
							return fmt.Errorf("system/default moved to %s", got)
						}

						return nil
					},
				),
			},
			{Config: config, PlanOnly: true},
			{
				PreConfig: backToOriginal,
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(certAddr, tfjsonpath.New("is_default"), knownvalue.Bool(true)),
						plancheck.ExpectKnownValue(certAddr, tfjsonpath.New("common_name"), knownvalue.StringExact("tfacc-a.example.com")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "is_default", "true"),
					defaultIs(f, certAddr),
					importCount(f, 1),
				),
			},
			{Config: unset, PlanOnly: true},
			{
				PreConfig: backToOriginal,
				Config:    unset,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionNoop)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "is_default", "false"),
					defaultIs(f, ""),
				),
			},
		},
	})

	if n := f.Calls(setMethod); n != 2 {
		t.Errorf("%d writes of the default, want 2: the create and the update", n)
	}
}

// An existing certificate becomes the default together with a new description
// or new material. A lost answer to the write that does it is settled by
// reading.
func TestCertificateUpdatedToDefault(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")
	backToOriginal := func() { f.MakeDefaultCertificate(dsmfake.DefaultCertificateID) }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             certCount(f, 1),
		Steps: []resource.TestStep{
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n  is_default = false\n")},
			{
				Config: certConfig(f, "tfacc-cert-2", a, 1, "  deletion_protection = false\n  is_default = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "description", "tfacc-cert-2"),
					resource.TestCheckResourceAttr(certAddr, "is_default", "true"),
					defaultIs(f, certAddr),
				),
			},
			{
				PreConfig: func() {
					backToOriginal()
					f.LoseReplyOnce(setMethod)
				},
				Config: certConfig(f, "tfacc-cert-2", b, 1, "  deletion_protection = false\n  is_default = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-b.example.com"),
					resource.TestCheckResourceAttr(certAddr, "is_default", "true"),
					defaultIs(f, certAddr),
				),
			},
			{
				// An update DSM takes but does not show is an error, and
				// planned again.
				PreConfig: func() {
					backToOriginal()
					f.IgnoreOnce(setMethod)
				},
				Config:      certConfig(f, "tfacc-cert-2", b, 1, "  deletion_protection = false\n  is_default = true\n"),
				ExpectError: spaced("is not listed as DSM's default certificate"),
			},
			{
				Config: certConfig(f, "tfacc-cert-2", b, 1, "  deletion_protection = false\n  is_default = true\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionUpdate)},
				},
				Check: defaultIs(f, certAddr),
			},
			{
				PreConfig: backToOriginal,
				Config:    certConfig(f, "tfacc-cert-2", b, 1, "  deletion_protection = false\n"),
			},
		},
	})
}

// A new certificate DSM does not make the default is kept in state, tainted,
// under the id it has.
func TestCertificateCreatedButNotDefault(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n  is_default = true\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.IgnoreOnce(setMethod) },
				Config:      config,
				ExpectError: spaced("DSM certificate created, but not made the default"),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					certCount(f, 2),
					defaultIs(f, certAddr),
				),
			},
			{
				PreConfig: func() { f.MakeDefaultCertificate(dsmfake.DefaultCertificateID) },
				Config:    certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n"),
			},
		},
	})
}

// DSM always has one default certificate, so false on the one that is the
// default is refused before anything is written, a new description included,
// and taken once another certificate is the default.
func TestCertificateDefaultCannotBeUnmade(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	notDefault := certConfig(f, "tfacc-cert-2", a, 1, "  deletion_protection = false\n  is_default = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n  is_default = true\n")},
			{Config: notDefault, ExpectError: spaced("make another certificate the default instead")},
			{
				PreConfig: func() {
					if got, _ := f.CertificateDescription("Crt001"); got != "tfacc-cert" {
						t.Errorf("the refused update changed the description to %q", got)
					}

					f.MakeDefaultCertificate(dsmfake.DefaultCertificateID)
				},
				Config: notDefault,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "description", "tfacc-cert-2"),
					resource.TestCheckResourceAttr(certAddr, "is_default", "false"),
					defaultIs(f, ""),
				),
			},
			{Config: notDefault, PlanOnly: true},
		},
	})
}

// One certificate takes the default over from another in one apply, whether the
// other leaves is_default unset or sets it to false, and whichever is updated
// first: the other's own write, which keeps a default certificate the default,
// never takes it back.
func TestCertificateDefaultHandedOver(t *testing.T) {
	t.Parallel()

	for label, tc := range map[string]struct {
		description, isDefault string
		planned                plancheck.ResourceActionType
	}{
		"unset":                {"tfacc-cert", "", plancheck.ResourceActionNoop},
		"false":                {"tfacc-cert", "  is_default = false\n", plancheck.ResourceActionUpdate},
		"unset and a new name": {"tfacc-cert-2", "", plancheck.ResourceActionUpdate},
		"false and a new name": {"tfacc-cert-2", "  is_default = false\n", plancheck.ResourceActionUpdate},
	} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
			b := acctest.NewTestCertificate(t, "tfacc-b.example.com")

			config := func(description, isDefault, second string) string {
				return certConfig(f, description, a, 1, "  deletion_protection = false\n"+isDefault) +
					strings.Replace(secondCertificate("tfacc-second", b), "\n}\n", "\n"+second+"}\n", 1)
			}

			after := config(tc.description, tc.isDefault, "  is_default = true\n")

			resource.UnitTest(t, resource.TestCase{
				// The certificate that hands over waits as long as the budget
				// for the other one, which a busy machine may delay.
				ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f), provider.WithReadBackBudget(30*time.Second)),
				CheckDestroy:             certCount(f, 1),
				Steps: []resource.TestStep{
					{
						Config: config("tfacc-cert", "  is_default = true\n", ""),
						Check:  defaultIs(f, certAddr),
					},
					{
						Config: after,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction(certAddr, tc.planned),
								plancheck.ExpectResourceAction(secondAddr, plancheck.ResourceActionUpdate),
							},
						},
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(certAddr, "description", tc.description),
							resource.TestCheckResourceAttr(secondAddr, "is_default", "true"),
							defaultIs(f, secondAddr),
						),
					},
					{
						Config: after,
						Check:  resource.TestCheckResourceAttr(certAddr, "is_default", "false"),
					},
					{
						PreConfig: func() { f.MakeDefaultCertificate(dsmfake.DefaultCertificateID) },
						Config:    config(tc.description, "", ""),
					},
				},
			})
		})
	}
}

// A destroy of the default certificate that DSM does not carry out says what
// to do first.
func TestCertificateDefaultNotDeleted(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             certCount(f, 1),
		Steps: []resource.TestStep{
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n  is_default = true\n")},
			{Config: acctest.FakeConfig(f, ""), ExpectError: spaced("make another certificate the default first")},
			{
				PreConfig: func() { f.MakeDefaultCertificate(dsmfake.DefaultCertificateID) },
				Config:    acctest.FakeConfig(f, ""),
				Check:     certCount(f, 1),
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

// An import whose reply is lost is found by its new id, description and
// identity, saved as tainted, and never sent again.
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

// Material replaced in DSM no longer matches the configuration: the refresh
// drops the PEM from state, and the next apply imports the configured material
// again, into the same certificate, without a new key version. Without the key
// it cannot.
func TestCertificateReplacedOutside(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")
	config := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { replaceInDSM(t, f, "Crt001", b) },
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-b.example.com"),
					resource.TestCheckNoResourceAttr(certAddr, "certificate_pem"),
				),
			},
			{Config: keylessConfig(f, "tfacc-cert", a, 1), PlanOnly: true, ExpectError: spaced("DSM holds a different certificate")},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "id", "Crt001"),
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-a.example.com"),
					resource.TestCheckResourceAttrSet(certAddr, "certificate_pem"),
					func(*terraform.State) error {
						if got := f.CertificateCommonName("Crt001"); got != "tfacc-a.example.com" {
							return fmt.Errorf("DSM's certificate is still %s", got)
						}

						return nil
					},
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// replaceInDSM imports tc into certificate id, as someone working in DSM does.
func replaceInDSM(t *testing.T, f *dsmfake.Fake, id string, tc acctest.TestCertificate) {
	t.Helper()

	ctx := context.Background()
	c, _ := dsmtest.FakeClient(t, f)

	// The client's write guard takes only an id it has read.
	cert, found, err := certificate.Find(ctx, c, id)
	if err != nil || !found {
		t.Fatalf("certificate %s: found %v, %v", id, found, err)
	}

	if _, err := certificate.Import(ctx, c, id, cert.Description, cert.IsDefault, certificate.Material{Key: tc.Key, Certificate: tc.Cert}); err != nil {
		t.Fatal(err)
	}
}

// A certificate deleted in DSM is created again.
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
// alone imports the material again, without a new key version. A refused one
// is DSM's error, although the certificate still reads as configured, and
// state keeps what DSM has.
func TestCertificateChain(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c := acctest.NewTestChain(t, "tfacc-c.example.com")
	other := acctest.NewTestChain(t, "tfacc-d.example.com")

	without := certConfig(f, "tfacc-cert", c, 1, "  deletion_protection = false\n")
	with := func(intermediate []byte) string {
		return certConfig(f, "tfacc-cert", c, 1, fmt.Sprintf("  intermediate_pem = %q\n  deletion_protection = false\n", intermediate))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: without,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "issuer_common_name", "tfacc-c.example.com CA"),
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-c.example.com"),
				),
			},
			{
				Config: with(c.Intermediate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "id", "Crt001"),
					importCount(f, 2),
				),
			},
			{
				// The same chain with other line endings.
				Config: with(bytes.ReplaceAll(c.Intermediate, []byte("\n"), []byte("\r\n"))),
				Check:  importCount(f, 2),
			},
			{
				// An intermediate that did not sign the certificate.
				Config:      with(other.Intermediate),
				ExpectError: spaced("the certificate does not verify against the intermediate certificates"),
			},
			{Config: with(c.Intermediate), Check: importCount(f, 3)},
		},
	})
}

// An import that only adds intermediates, whose reply is lost, cannot be
// confirmed by reading DSM back: the leaf's names and dates were the same
// before. It is an error, and state keeps the prior PEMs and version, so the
// next apply imports again, whether or not DSM took it.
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
			with := certConfig(f, "tfacc-cert", c, 1, fmt.Sprintf("  intermediate_pem = %q\n  deletion_protection = false\n", c.Intermediate))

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
						Check:  resource.TestCheckResourceAttrSet(certAddr, "intermediate_pem"),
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

// DSM keeps no description unique, and neither does the provider: two
// certificates of one apply take the same one, each keeps its own id, and each
// changes on its own from then on.
func TestCertificateSameDescription(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificate(t, "tfacc-b.example.com")

	both := func(first, second string) string {
		return certConfig(f, first, a, 1, "  deletion_protection = false\n") + secondCertificate(second, b)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             certCount(f, 1),
		Steps: []resource.TestStep{
			{
				Config: both("tfacc-cert", "tfacc-cert"),
				Check: resource.ComposeAggregateTestCheckFunc(
					certCount(f, 3),
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-a.example.com"),
					resource.TestCheckResourceAttr(secondAddr, "common_name", "tfacc-b.example.com"),
				),
			},
			{Config: both("tfacc-cert", "tfacc-cert"), PlanOnly: true},
			{Config: both("tfacc-cert", "tfacc-cert-2")},
			{
				// A rename onto a description in use.
				Config: both("tfacc-cert-2", "tfacc-cert-2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "description", "tfacc-cert-2"),
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-a.example.com"),
				),
			},
		},
	})
}

// An import whose reply is lost is told apart from a certificate DSM already
// has with the same description and the same material by its id: the one listed
// before the import stays as it is, and only the new one is replaced.
func TestCertificateLostReplyAmongTheSame(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificate(t, "tfacc-a.example.com")
	second := secondCertificate("tfacc-cert", a)
	both := certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n") + second

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, second),
				Check:  resource.TestCheckResourceAttr(secondAddr, "id", "Crt001"),
			},
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.Certificate.import", 100) },
				Config:      both,
				ExpectError: spaced("created, but the reply was lost"),
			},
			{
				Config: both,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectResourceAction(secondAddr, plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					certCount(f, 3),
					resource.TestCheckResourceAttr(secondAddr, "id", "Crt001"),
					resource.TestCheckResourceAttr(certAddr, "id", "Crt003"),
				),
			},
		},
	})
}

// An import that DSM does not confirm, and that leaves no new certificate, is
// an error with nothing in state: the next apply imports the certificate.
func TestCertificateImportNotConfirmed(t *testing.T) {
	t.Parallel()

	for label, unconfirmed := range map[string]func(*dsmfake.Fake){
		"lost before DSM acts":  func(f *dsmfake.Fake) { f.FailOnce("SYNO.Core.Certificate.import", 100) },
		"answered without data": func(f *dsmfake.Fake) { f.IgnoreOnce("SYNO.Core.Certificate.import") },
	} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			config := certConfig(f, "tfacc-cert", acctest.NewTestCertificate(t, "tfacc-a.example.com"), 1, "  deletion_protection = false\n")

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{
						PreConfig:   func() { unconfirmed(f) },
						Config:      config,
						ExpectError: spaced("DSM certificate may have been created"),
					},
					{
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionCreate)},
						},
						Check: certCount(f, 2),
					},
				},
			})
		})
	}
}

// A new certificate that cannot be read back is saved as tainted under the id
// DSM answered, so the next apply replaces it instead of importing a second
// one.
func TestCertificateCreatedButNotReadBack(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := certConfig(f, "tfacc-cert", acctest.NewTestCertificate(t, "tfacc-a.example.com"), 1, "  deletion_protection = false\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailListAfterImport(103) },
				Config:      config,
				ExpectError: spaced("DSM certificate created, but not read back"),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(certAddr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					certCount(f, 2),
					resource.TestCheckResourceAttr(certAddr, "id", "Crt002"),
				),
			},
		},
	})
}

// An ECDSA certificate, its key in the SEC1 form, is imported and replaced
// like an RSA one.
func TestCertificateECDSA(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	a := acctest.NewTestCertificateECDSA(t, "tfacc-a.example.com")
	b := acctest.NewTestCertificateECDSA(t, "tfacc-b.example.com")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             certCount(f, 1),
		Steps: []resource.TestStep{
			{
				Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n"),
				Check:  resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-a.example.com"),
			},
			{Config: certConfig(f, "tfacc-cert", a, 1, "  deletion_protection = false\n"), PlanOnly: true},
			{
				Config: certConfig(f, "tfacc-cert", b, 1, "  deletion_protection = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(certAddr, "id", "Crt001"),
					resource.TestCheckResourceAttr(certAddr, "common_name", "tfacc-b.example.com"),
				),
			},
		},
	})
}

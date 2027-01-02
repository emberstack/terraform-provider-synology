package surveillancestation_test

import (
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	licenseAddr   = "synology_surveillancestation_license.test"
	licenseAdd    = "SYNO.SurveillanceStation.License.AddKey"
	licenseDelete = "SYNO.SurveillanceStation.License.DeleteKey"

	// Made-up keys in the form Surveillance Station lists them.
	licenseKeyA = "TESTKEY0000000000001"
	licenseKeyB = "TESTKEY0000000000002"
)

func licenseEnv(t *testing.T, f *dsmfake.Fake) map[string]string {
	t.Helper()

	return acctest.CheckedEnv(t, f)
}

func licenseConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_surveillancestation_license\" \"test\" {\n"+body+"\n}\n")
}

// licenseHeld checks which keys the fake holds, the entry of the licences the
// model comes with left out.
func licenseHeld(f *dsmfake.Fake, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var held []string

		for _, id := range f.LicenseIDs() {
			if key := f.LicenseKey(id); key != "default" {
				held = append(held, key)
			}
		}

		if fmt.Sprint(held) != fmt.Sprint(want) {
			return fmt.Errorf("the fake holds the keys %v, want %v", held, want)
		}

		return nil
	}
}

func licenseID(f *dsmfake.Fake, key string) func(*terraform.State) (string, error) {
	return func(*terraform.State) (string, error) {
		for _, id := range f.LicenseIDs() {
			if f.LicenseKey(id) == key {
				return strconv.FormatInt(id, 10), nil
			}
		}

		return "", fmt.Errorf("the fake holds no licence with the key %s", key)
	}
}

func TestSurveillanceStationLicenseLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IssueLicenseKey(licenseKeyA, 4)
	f.IssueLicenseKey(licenseKeyB, 8)

	var first string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		CheckDestroy:             licenseHeld(f),
		Steps: []resource.TestStep{
			{
				Config: licenseConfig(f, `  key                 = "`+licenseKeyA+`"
  deletion_protection = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(licenseAddr, "id"),
					resource.TestCheckResourceAttr(licenseAddr, "quota", "4"),
					resource.TestCheckResourceAttrSet(licenseAddr, "installed_at"),
					resource.TestCheckNoResourceAttr(licenseAddr, "expires_at"),
					resource.TestCheckResourceAttr(licenseAddr, "expired", "false"),
					licenseHeld(f, licenseKeyA),
					func(s *terraform.State) error {
						first = s.RootModule().Resources[licenseAddr].Primary.Attributes["id"]
						return nil
					},
				),
			},
			{
				// An import is protected, unlike the configuration.
				ResourceName:            licenseAddr,
				ImportState:             true,
				ImportStateIdFunc:       licenseID(f, licenseKeyA),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				// A new key replaces the licence.
				Config: licenseConfig(f, `  key                 = "`+licenseKeyB+`"
  deletion_protection = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(licenseAddr, "quota", "8"),
					licenseHeld(f, licenseKeyB),
					func(s *terraform.State) error {
						if id := s.RootModule().Resources[licenseAddr].Primary.Attributes["id"]; id == first {
							return fmt.Errorf("the licence kept the id %s: it was not replaced", id)
						}

						return nil
					},
				),
			},
		},
	})
}

func TestSurveillanceStationLicenseProtected(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IssueLicenseKey(licenseKeyA, 4)
	f.IssueLicenseKey(licenseKeyB, 8)

	protected := licenseConfig(f, `  key = "`+licenseKeyA+`"`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		CheckDestroy:             licenseHeld(f),
		Steps: []resource.TestStep{
			{
				Config: protected,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(licenseAddr, "deletion_protection", "true"),
					licenseHeld(f, licenseKeyA),
				),
			},
			{
				Config:      protected,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				Config:      licenseConfig(f, `  key = "`+licenseKeyB+`"`),
				ExpectError: regexp.MustCompile(`does not replace for a new key`),
			},
			{
				Config: licenseConfig(f, `  key                 = "`+licenseKeyA+`"
  deletion_protection = false`),
				Check: licenseHeld(f, licenseKeyA),
			},
		},
	})
}

// A replacement is no destroy plan, so the plan does not refuse it: the delete
// does, before it sends anything.
func TestSurveillanceStationLicenseReplaceKeepsProtected(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IssueLicenseKey(licenseKeyA, 4)

	config := licenseConfig(f, `  key = "`+licenseKeyA+`"`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		Steps: []resource.TestStep{
			{Config: config},
			{
				Taint:       []string{licenseAddr},
				Config:      config,
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				// Gone in Surveillance Station, so that the test has nothing
				// to destroy.
				PreConfig: func() {
					ids := f.LicenseIDs()
					if n := f.Calls(licenseDelete); n != 0 || len(ids) != 2 || f.LicenseKey(ids[1]) != licenseKeyA {
						t.Errorf("after the refused replace: %d deletes sent, licences %v; want none and the key kept", n, ids)
						return
					}

					f.RemoveLicense(ids[1])
				},
				Config: acctest.FakeConfig(f, ""),
			},
		},
	})
}

// A key that comes from another resource is not known until apply, and only
// the apply can tell whether it is the key the licence has. A protected
// licence plans no replace for one: the same key keeps the licence, without
// giving the key back and activating it again, and another key is refused
// before anything is sent. Without protection, the licence is replaced.
func TestSurveillanceStationLicenseKeyKnownAtApply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IssueLicenseKey(licenseKeyA, 4)
	f.IssueLicenseKey(licenseKeyB, 8)

	// The output of a terraform_data is unknown in the plan that replaces it
	// or changes its input.
	config := func(key, round, body string) string {
		return acctest.FakeConfig(f, `
resource "terraform_data" "key" {
  input            = "`+key+`"
  triggers_replace = "`+round+`"
}

resource "synology_surveillancestation_license" "test" {
  key = terraform_data.key.output
`+body+`
}
`)
	}

	sent := func(adds, deletes int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if a, d := f.Calls(licenseAdd), f.Calls(licenseDelete); a != adds || d != deletes {
				return fmt.Errorf("AddKey sent %d times and DeleteKey %d, want %d and %d", a, d, adds, deletes)
			}

			return nil
		}
	}

	planned := func(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(licenseAddr, action)}}
	}

	const unprotected = `  deletion_protection = false`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		CheckDestroy:             licenseHeld(f),
		Steps: []resource.TestStep{
			{
				Config: config(licenseKeyA, "1", ""),
				Check:  resource.ComposeAggregateTestCheckFunc(licenseHeld(f, licenseKeyA), sent(1, 0)),
			},
			{
				// The same key, known at apply only: the licence stays.
				Config:           config(licenseKeyA, "2", ""),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(licenseAddr, "key", licenseKeyA),
					licenseHeld(f, licenseKeyA), sent(1, 0),
				),
			},
			{
				// Another key, known at apply only: refused there.
				Config:           config(licenseKeyB, "2", ""),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
				ExpectError:      wrapped("does not replace for a new key"),
			},
			{
				// Nothing was sent for it. Protection is turned off in place,
				// with the key unknown again.
				Config:           config(licenseKeyA, "3", unprotected),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(licenseAddr, "deletion_protection", "false"),
					licenseHeld(f, licenseKeyA), sent(1, 0),
				),
			},
			{
				// Unprotected, a key that is not known replaces the licence.
				Config:           config(licenseKeyB, "3", unprotected),
				ConfigPlanChecks: planned(plancheck.ResourceActionReplace),
				Check:            resource.ComposeAggregateTestCheckFunc(licenseHeld(f, licenseKeyB), sent(2, 1)),
			},
		},
	})
}

func TestSurveillanceStationLicenseRefusesHeldKey(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddLicense(licenseKeyA, 4)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		Steps: []resource.TestStep{{
			Config:      licenseConfig(f, `  key = "`+licenseKeyA+`"`),
			ExpectError: regexp.MustCompile(`Licence key already added`),
		}},
	})

	if n := f.Calls(licenseAdd); n != 0 {
		t.Fatalf("AddKey sent %d times for a key Surveillance Station holds", n)
	}
}

func TestSurveillanceStationLicenseKeyForm(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for _, key := range []string{"testkey0000000000001", "TESTK-EY000-00000-00001", "default", ""} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
			Steps: []resource.TestStep{{
				Config:      licenseConfig(f, `  key = "`+key+`"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid licence key`),
			}},
		})
	}
}

func TestSurveillanceStationLicenseDeletedOutside(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IssueLicenseKey(licenseKeyA, 4)

	config := licenseConfig(f, `  key                 = "`+licenseKeyA+`"
  deletion_protection = false`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		CheckDestroy:             licenseHeld(f),
		Steps: []resource.TestStep{
			{Config: config, Check: licenseHeld(f, licenseKeyA)},
			{
				PreConfig: func() {
					for _, id := range f.LicenseIDs() {
						if f.LicenseKey(id) == licenseKeyA {
							f.RemoveLicense(id)
						}
					}
				},
				Config: config,
				Check:  licenseHeld(f, licenseKeyA),
			},
		},
	})

	if n := f.Calls(licenseAdd); n != 2 {
		t.Fatalf("AddKey sent %d times, want 2: the licence deleted outside Terraform was not added again", n)
	}
}

func TestSurveillanceStationLicenseLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IssueLicenseKey(licenseKeyA, 4)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		CheckDestroy:             licenseHeld(f),
		Steps: []resource.TestStep{{
			// The add is done, and its reply is lost: the key shows it.
			PreConfig: func() { f.FailAfterOnce(licenseAdd, 117) },
			Config: licenseConfig(f, `  key                 = "`+licenseKeyA+`"
  deletion_protection = false`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(licenseAddr, "quota", "4"),
				licenseHeld(f, licenseKeyA),
			),
		}},
	})

	if n := f.Calls(licenseAdd); n != 1 {
		t.Fatalf("AddKey sent %d times, want 1", n)
	}
}

func TestSurveillanceStationLicenseRefusesDefault(t *testing.T) {
	t.Parallel()

	// Surveillance Station lists the entry of the licences the model comes
	// with only beside a key.
	f := dsmfake.New(t)
	f.AddLicense(licenseKeyB, 8)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		Steps: []resource.TestStep{{
			Config:        licenseConfig(f, `  key = "`+licenseKeyA+`"`),
			ResourceName:  licenseAddr,
			ImportState:   true,
			ImportStateId: "0",
			ExpectError:   regexp.MustCompile(`Not a licence key`),
		}},
	})
}

func TestSurveillanceStationLicenseUnknownKey(t *testing.T) {
	t.Parallel()

	// The fake's activation server knows no key.
	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		Steps: []resource.TestStep{{
			Config:      licenseConfig(f, `  key = "`+licenseKeyA+`"`),
			ExpectError: regexp.MustCompile(`does not take it for a licence key`),
		}},
	})

	if n := f.Calls(licenseAdd); n != 0 {
		t.Fatalf("AddKey sent %d times for a key the verification refused", n)
	}
}

func TestSurveillanceStationLicenseVerifyFails(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IssueLicenseKey(licenseKeyA, 4)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(licenseEnv(t, f)),
		Steps: []resource.TestStep{{
			// A verification whose outcome is unknown changed nothing: the
			// add was never sent, so there is nothing to look for.
			PreConfig:   func() { f.FailOnce("SYNO.SurveillanceStation.License.VerifyKey", 117) },
			Config:      licenseConfig(f, `  key = "`+licenseKeyA+`"`),
			ExpectError: regexp.MustCompile(`Adding Surveillance Station licence`),
		}},
	})

	if n := f.Calls(licenseAdd); n != 0 {
		t.Fatalf("AddKey sent %d times after a failed verification", n)
	}
}

package appportal_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const profileAddr = "synology_appportal_access_control_profile.test"

func profileConfig(f *dsmfake.Fake, name, rules string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_access_control_profile" "test" {
  name  = %q
  rules = %s
}
`, name, rules))
}

func profilesInDSM(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := len(f.AccessControlProfiles()); got != want {
			return fmt.Errorf("DSM has %d profiles, want %d", got, want)
		}

		return nil
	}
}

func TestAccessControlProfileLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             profilesInDSM(f, 0),
		Steps: []resource.TestStep{
			{
				Config: profileConfig(f, "tfacc-acl", `[{ address = "192.0.2.0/24", allow = true }, { allow = false }]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(profileAddr, "id"),
					resource.TestCheckResourceAttr(profileAddr, "rules.#", "2"),
					resource.TestCheckResourceAttr(profileAddr, "rules.0.address", "192.0.2.0/24"),
					resource.TestCheckNoResourceAttr(profileAddr, "rules.1.address"),
					resource.TestCheckResourceAttr(profileAddr, "rules.1.allow", "false"),
					func(*terraform.State) error {
						rules := f.AccessControlProfiles()[0]["rules"].([]any)
						if rules[1].(map[string]any)["address"] != "" {
							return fmt.Errorf("DSM's catch-all address = %v, want \"\"", rules[1])
						}

						return nil
					},
				),
			},
			{
				Config: profileConfig(f, "tfacc-acl-2", `[{ address = "2001:db8::/32", allow = true }]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(profileAddr, "name", "tfacc-acl-2"),
					resource.TestCheckResourceAttr(profileAddr, "rules.#", "1"),
					profilesInDSM(f, 1),
				),
			},
			{
				ResourceName:      profileAddr,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) { return s.RootModule().Resources[profileAddr].Primary.ID, nil },
			},
			{
				ResourceName:    profileAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Deleted in DSM: created again.
				PreConfig: func() {
					for _, p := range f.AccessControlProfiles() {
						f.RemoveAccessControlProfile(p["UUID"].(string))
					}
				},
				Config: profileConfig(f, "tfacc-acl-2", `[{ address = "2001:db8::/32", allow = true }]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(profileAddr, plancheck.ResourceActionCreate)},
				},
				Check: profilesInDSM(f, 1),
			},
		},
	})
}

// Rules changed in DSM after the plan was made (here a plan made with
// -refresh=false) are not overwritten.
func TestAccessControlProfileChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: profileConfig(f, "tfacc-acl", `[{ address = "192.0.2.0/24", allow = true }]`)},
			{
				PreConfig: func() {
					id := f.AccessControlProfiles()[0]["UUID"].(string)
					f.SetAccessControlProfileRules(id, []map[string]any{{"address": "198.51.100.0/24", "access": false}, {"address": "192.0.2.0/24", "access": true}})
				},
				Config:      profileConfig(f, "tfacc-acl", `[{ address = "192.0.2.0/24", allow = true }, { allow = false }]`),
				ExpectError: regexp.MustCompile(`Access control profile changed after the plan`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.AppPortal.AccessControl.update"); n != 0 {
		t.Errorf("%d updates; a profile DSM changed after the plan is not overwritten", n)
	}
}

// A profile a rule or an application uses is not deleted: DSM would leave them
// without access control.
func TestAccessControlProfileInUse(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetApplication("SYNO.SDS.Tfacc", "Tfacc App", "tfacc")

	profile := profileConfig(f, "tfacc-acl", `[{ allow = true }]`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: profile,
				Check: func(s *terraform.State) error {
					rule := otherRule("tfacc-user", "tfacc-user.example.com", 443)
					rule["frontend"].(map[string]any)["acl"] = s.RootModule().Resources[profileAddr].Primary.ID
					f.SetReverseProxyRule(rule)
					f.SetAppProfile("SYNO.SDS.Tfacc", s.RootModule().Resources[profileAddr].Primary.ID)

					return nil
				},
			},
			{
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(spaced(`is used by reverse proxy rule "tfacc-user", application "Tfacc App"`)),
			},
			{
				// Once nothing uses it, the profile goes too.
				PreConfig: func() {
					f.SetAppProfile("SYNO.SDS.Tfacc", "")

					for _, rule := range f.ReverseProxyRules() {
						f.RemoveReverseProxyRule(rule["UUID"].(string))
					}
				},
				Config: acctest.FakeConfig(f, ""),
				Check:  profilesInDSM(f, 0),
			},
		},
	})
}

// A profile deleted in DSM after the plan was made (here a plan made with
// -refresh=false) is reported, not created again.
func TestAccessControlProfileMissingOnUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: profileConfig(f, "tfacc-acl", `[{ allow = true }]`)},
			{
				PreConfig: func() {
					for _, p := range f.AccessControlProfiles() {
						f.RemoveAccessControlProfile(p["UUID"].(string))
					}
				},
				Config:      profileConfig(f, "tfacc-acl", `[{ allow = false }]`),
				ExpectError: regexp.MustCompile(spaced(`Access control profile is missing on DSM`)),
			},
		},
	})

	if n := f.Calls("SYNO.Core.AppPortal.AccessControl.update"); n != 0 {
		t.Errorf("%d updates of a profile DSM no longer lists", n)
	}
}

func TestAccessControlProfileRefusals(t *testing.T) {
	t.Parallel()

	t.Run("taken name", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{
				{Config: acctest.FakeConfig(f, `
resource "synology_appportal_access_control_profile" "a" {
  name  = "tfacc-acl"
  rules = [{ allow = true }]
}
`)},
				{
					Config: acctest.FakeConfig(f, `
resource "synology_appportal_access_control_profile" "a" {
  name  = "tfacc-acl"
  rules = [{ allow = true }]
}

resource "synology_appportal_access_control_profile" "b" {
  name  = "tfacc-acl"
  rules = [{ allow = false }]
}
`),
					ExpectError: regexp.MustCompile(spaced(`already has an access control profile named "tfacc-acl"`)),
				},
			},
		})
	})

	t.Run("invalid address", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      profileConfig(f, "tfacc-acl", `[{ address = "192.0.2.0/33", allow = true }]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(spaced(`is not a CIDR prefix`)),
			}},
		})
	})

	t.Run("lost reply", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.FailAfterOnce("SYNO.Core.AppPortal.AccessControl.create", 100)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      profileConfig(f, "tfacc-acl", `[{ allow = true }]`),
				ExpectError: regexp.MustCompile(spaced(`created, but the reply was lost`)),
			}},
		})

		if n := f.Calls("SYNO.Core.AppPortal.AccessControl.create"); n != 1 {
			t.Errorf("%d creates; a write is never sent twice", n)
		}
	})
}

// One destroy removes a rule and the profile it uses: the rule goes first.
func TestAccessControlProfileDestroyedWithRule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(profilesInDSM(f, 0), rulesInDSM(f, 0)),
		Steps: []resource.TestStep{{
			Config: profileConfig(f, "tfacc-acl", `[{ allow = true }]`) + `
resource "synology_appportal_reverse_proxy" "test" {
  description               = "tfacc-rule"
  source                    = { protocol = "https", hostname = "tfacc-rule.example.com", port = 443 }
  destination               = { protocol = "http", hostname = "localhost", port = 5000 }
  access_control_profile_id = synology_appportal_access_control_profile.test.id
}
`,
		}},
	})
}

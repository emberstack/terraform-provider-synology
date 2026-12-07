package apppriv_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const privAddress = "synology_app_privileges.test"

// A user deleted and created again under the same name outside Terraform
// (new uid; DSM dropped the old account's rule) is not given the rule as an
// in-place update: the refresh forgets the rules with a warning, and the
// plan shows creating them, bound to the new uid.
func TestAppPrivilegesReplacedPrincipal(t *testing.T) {
	t.Parallel()

	f := privFake(t)
	body := `  users = { "tfacc-u" = { access = "deny" } }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: privConfig(f, "SYNO.FTP", body),
				Check:  resource.TestCheckResourceAttr(privAddress, "user_ids.tfacc-u", "1100"),
			},
			{
				PreConfig: func() { f.ReplaceUser("tfacc-u") },
				Config:    privConfig(f, "SYNO.FTP", body),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(privAddress, plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=;deny=0.0.0.0"),
					resource.TestCheckResourceAttrWith(privAddress, "user_ids.tfacc-u", func(v string) error {
						if v == "1100" {
							return fmt.Errorf("user_ids still holds the old account's uid")
						}

						return nil
					}),
				),
			},
		},
	})
}

// A group deleted and created again under the same name outside Terraform:
// the new group has no rule (DSM drops the old one's with the group), so the
// create the plan shows succeeds, bound to the new gid, and the untouched
// user's rule stays. The group's rule changes in the same step because
// create passes over a rule that already equals the configuration.
func TestAppPrivilegesReplacedGroup(t *testing.T) {
	t.Parallel()

	f := privFake(t)
	user := `  users = { "tfacc-v" = { access = "allow" } }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: privConfig(f, "SYNO.FTP", user+"\n"+`  groups = { "tfacc-g" = { access = "deny" } }`),
				Check:  resource.TestCheckResourceAttr(privAddress, "group_ids.tfacc-g", "65600"),
			},
			{
				PreConfig: func() { f.ReplaceGroup("tfacc-g") },
				Config:    privConfig(f, "SYNO.FTP", user+"\n"+`  groups = { "tfacc-g" = { access = "allow" } }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(privAddress, plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRule(f, "SYNO.FTP", "group", "tfacc-g", "allow=0.0.0.0;deny="),
					dsmRule(f, "SYNO.FTP", "user", "tfacc-v", "allow=0.0.0.0;deny="),
					resource.TestCheckResourceAttr(privAddress, "group_ids.tfacc-g", "65537"),
					resource.TestCheckResourceAttr(privAddress, "user_ids.tfacc-v", "1101"),
				),
			},
		},
	})
}

// A replaced group whose new incarnation someone gave a rule: the create
// that follows the refresh refuses to take it over.
func TestAppPrivilegesReplacedGroupHasRule(t *testing.T) {
	t.Parallel()

	f := privFake(t)
	body := `  groups = { "tfacc-g" = { access = "deny" } }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: privConfig(f, "SYNO.FTP", body)},
			{
				PreConfig: func() {
					f.ReplaceGroup("tfacc-g")
					f.SetAppRule("SYNO.FTP", "group", "tfacc-g", []string{"0.0.0.0"}, nil)
				},
				Config:      privConfig(f, "SYNO.FTP", body),
				ExpectError: regexp.MustCompile(`(?s)already has rules.*group "tfacc-g"`),
			},
		},
	})

	if got := f.AppRule("SYNO.FTP", "group", "tfacc-g"); got != "allow=0.0.0.0;deny=" {
		t.Fatalf("the new group's rule is %q, want the one it was given", got)
	}
}

// A principal replaced between the plan and the apply: the apply refuses
// instead of giving the new account the rule planned for the old one.
func TestAppPrivilegesReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "deny" }, "tfacc-v" = { access = "deny" } }`)},
			{
				// The plan reads the user list once, the apply again.
				PreConfig:   func() { f.ReplaceUserOnRead(2, "tfacc-u") },
				Config:      privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "deny" }, "tfacc-v" = { access = "allow" } }`),
				ExpectError: regexp.MustCompile(`(?s)User or group was replaced outside Terraform.*user "tfacc-u"`),
			},
		},
	})

	if got := f.AppRule("SYNO.FTP", "user", "tfacc-u"); got != "" {
		t.Fatalf("the new user has the rule %q, want none", got)
	}

	if got := f.AppRule("SYNO.FTP", "user", "tfacc-v"); got != "allow=;deny=0.0.0.0" {
		t.Fatalf("tfacc-v's rule is %q; nothing may be written", got)
	}
}

// Addresses DSM would store in another form are refused at plan time: the
// read-back would never match (DSM 7.4.1 shortens and lower-cases IPv6, and
// writes an IPv4-mapped address as IPv4).
func TestAppPrivilegesAddressForm(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	cases := map[string]string{
		"2001:DB8::1":          "2001:db8::1",
		"2001:db8:0:0:0:0:0:2": "2001:db8::2",
		"2001:DB8::/32":        "2001:db8::/32",
		// Host bits under a prefix are kept; only the address is shortened.
		"2001:DB8:2:0:0:0:0:7/48": "2001:db8:2::7/48",
		"::ffff:192.0.2.1":        "192.0.2.1",
	}

	var steps []resource.TestStep
	for sent, form := range cases {
		steps = append(steps, resource.TestStep{
			Config:      privConfig(f, "SYNO.FTP", fmt.Sprintf(`  users = { "tfacc-u" = { access = "custom", allow_ips = [%q] } }`, sent)),
			ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)not in the form DSM stores.*write %q`, form)),
		})
	}

	// DSM keeps host bits under a mask or a prefix, and a /255.255.255.255
	// mask.
	steps = append(steps, resource.TestStep{
		Config: privConfig(f, "SYNO.FTP",
			`  users = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.5/255.255.255.0", "192.0.2.1/255.255.255.255", "2001:db8:1::5/64"] } }`),
		Check: resource.TestCheckResourceAttr(privAddress, "users.tfacc-u.allow_ips.#", "3"),
	})

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})
}

// selfFake is privFake with the provider's own account in DSM and in
// tfacc-mine.
func selfFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := privFake(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-mine", "gid": 65601, "description": ""})
	f.SetMembers("tfacc-mine", f.Username)

	return f
}

// Rules that could deny the provider's own account an application are
// refused at plan time (the steps only plan): deny or custom for the account
// itself, or for a group it belongs to.
func TestAppPrivilegesProviderAccount(t *testing.T) {
	t.Parallel()

	f := selfFake(t)

	cases := []string{
		fmt.Sprintf(`  users = { %q = { access = "deny" } }`, f.Username),
		fmt.Sprintf(`  users = { %q = { access = "custom", allow_ips = ["192.0.2.1"] } }`, f.Username),
		`  groups = { "tfacc-mine" = { access = "deny" } }`,
		`  groups = { "administrators" = { access = "deny" } }`,
		`  groups = { "users" = { access = "custom", deny_ips = ["192.0.2.1"] } }`,
	}

	steps := make([]resource.TestStep, 0, len(cases)+1)
	for _, body := range cases {
		steps = append(steps, resource.TestStep{
			Config:      privConfig(f, "SYNO.SDS.App.FileStation3.Instance", body),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`provider's own account is never denied an application`),
		})
	}

	// Allowing it, and denying groups it is not in, are fine.
	steps = append(steps, resource.TestStep{
		Config: privConfig(f, "SYNO.SDS.App.FileStation3.Instance", fmt.Sprintf(`
  users  = { %q = { access = "allow" } }
  groups = { "tfacc-g" = { access = "deny" }, "tfacc-mine" = { access = "allow" } }
`, f.Username)),
		Check: dsmRule(f, "SYNO.SDS.App.FileStation3.Instance", "group", "tfacc-g", "allow=;deny=0.0.0.0"),
	})

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})

	if got := f.AppRule("SYNO.SDS.App.FileStation3.Instance", "group", "tfacc-mine"); got != "allow=0.0.0.0;deny=" {
		t.Fatalf("tfacc-mine's rule is %q", got)
	}
}

// A group the provider's account joins in the same apply is checked again
// when the rules are written.
func TestAppPrivilegesProviderAccountAtApply(t *testing.T) {
	t.Parallel()

	f := selfFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_group" "new" {
  name                = "tfacc-new"
  deletion_protection = false
}

resource "synology_group_members" "new" {
  group   = synology_group.new.name
  members = [%q]
}

resource "synology_app_privileges" "test" {
  app_id     = "SYNO.FTP"
  groups     = { "tfacc-new" = { access = "deny" } }
  depends_on = [synology_group_members.new]
}
`, f.Username)),
			ExpectError: regexp.MustCompile(`provider's own account is never denied an application`),
		}},
	})

	if got := f.AppRule("SYNO.FTP", "group", "tfacc-new"); got != "" {
		t.Fatalf("the rule was written: %q", got)
	}
}

// The provider's account joins a group after the final plan (the fake adds
// it when the apply checks the application): the apply's own check, against
// DSM's membership then, refuses the rule.
func TestAppPrivilegesProviderAccountJoinsAfterPlan(t *testing.T) {
	t.Parallel()

	f := selfFake(t)
	f.SetMembersOnAppListRead(1, "tfacc-g", f.Username)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      privConfig(f, "SYNO.FTP", `  groups = { "tfacc-g" = { access = "deny" } }`),
			ExpectError: regexp.MustCompile(`(?s)provider's own account is a member of "tfacc-g"`),
		}},
	})

	if got := f.AppRule("SYNO.FTP", "group", "tfacc-g"); got != "" {
		t.Fatalf("the rule was written: %q", got)
	}
}

// An address known only at apply does not fail validation: the rule is
// checked once every value is known.
func TestAppPrivilegesUnknownAddress(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "terraform_data" "ip" {
  input = "198.51.100.7"
}

resource "synology_app_privileges" "test" {
  app_id = "SYNO.FTP"
  users  = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.1", terraform_data.ip.output] } }
}
`),
			Check: dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=192.0.2.1,198.51.100.7;deny="),
		}},
	})
}

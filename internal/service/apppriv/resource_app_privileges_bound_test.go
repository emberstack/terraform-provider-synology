package apppriv_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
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

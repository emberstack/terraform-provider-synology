package delegation_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

const rolesAddress = "synology_delegated_roles.test"

// A user deleted and created again under the same name outside Terraform
// (new uid; DSM dropped the old account's roles) is not regranted as an
// in-place update: the refresh forgets the roles with a warning, and the
// plan shows creating them for the new account, bound to its uid.
func TestDelegatedRolesReplacedPrincipal(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: rolesConfig(f, "user", "tfacc-u", "local_account"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRoles(f, "user", "tfacc-u", "local_account"),
					resource.TestCheckResourceAttr(rolesAddress, "principal_id", "1100"),
				),
			},
			{
				PreConfig: func() { f.ReplaceUser("tfacc-u") },
				Config:    rolesConfig(f, "user", "tfacc-u", "local_account"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(rolesAddress, plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRoles(f, "user", "tfacc-u", "local_account"),
					resource.TestCheckResourceAttrWith(rolesAddress, "principal_id", func(v string) error {
						if v == "1100" {
							return fmt.Errorf("principal_id is still the old account's uid")
						}

						return nil
					}),
				),
			},
		},
	})
}

// A group deleted and created again under the same name outside Terraform:
// the new group holds none of the old one's roles (DSM drops them with the
// group), so the create the plan shows succeeds, bound to the new gid.
func TestDelegatedRolesReplacedGroup(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: rolesConfig(f, "group", "tfacc-g", "shared_folder"),
				Check:  resource.TestCheckResourceAttr(rolesAddress, "principal_id", "65600"),
			},
			{
				PreConfig: func() { f.ReplaceGroup("tfacc-g") },
				Config:    rolesConfig(f, "group", "tfacc-g", "shared_folder"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(rolesAddress, plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRoles(f, "group", "tfacc-g", "shared_folder"),
					resource.TestCheckResourceAttr(rolesAddress, "principal_id", "65537"),
				),
			},
		},
	})
}

// A replaced group whose new incarnation someone gave roles: the refresh
// forgets the old roles, and the create refuses to take over the new ones.
func TestDelegatedRolesReplacedGroupHoldsRoles(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: rolesConfig(f, "group", "tfacc-g", "shared_folder")},
			{
				PreConfig: func() {
					f.ReplaceGroup("tfacc-g")
					f.SetRoles("group", "tfacc-g", "login")
				},
				Config:      rolesConfig(f, "group", "tfacc-g", "shared_folder"),
				ExpectError: regexp.MustCompile(`already holds login`),
				Check:       dsmRoles(f, "group", "tfacc-g", "login"),
			},
		},
	})

	if got := f.Roles("group", "tfacc-g"); got != "login" {
		t.Fatalf("roles of the new group = %q, want login", got)
	}
}

// A principal replaced between the plan and the apply: the apply refuses
// instead of giving the new account the roles planned for the old one.
func TestDelegatedRolesReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: rolesConfig(f, "user", "tfacc-u", "service")},
			{
				// The plan reads the user list once, the apply again.
				PreConfig:   func() { f.ReplaceUserOnRead(2, "tfacc-u") },
				Config:      rolesConfig(f, "user", "tfacc-u", "service", "local_account"),
				ExpectError: regexp.MustCompile(`(?s)User was replaced outside Terraform.*terraform plan again`),
			},
			{
				// The next plan forgets the old roles and creates them.
				Config: rolesConfig(f, "user", "tfacc-u", "service", "local_account"),
				Check:  dsmRoles(f, "user", "tfacc-u", "local_account,service"),
			},
		},
	})
}

// Destroying roles of a principal replaced since the refresh leaves the new
// principal's roles alone: DSM dropped the ones Terraform managed.
func TestDelegatedRolesDestroyAfterReplacement(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: rolesConfig(f, "user", "tfacc-u", "service")},
			{
				// The refresh reads the user list and the roles once; the
				// destroy reads them again, after someone replaced the user
				// and gave the new one a role.
				PreConfig: func() {
					f.ReplaceUserOnRead(2, "tfacc-u")
					f.SetRolesOnRead(2, "user", "tfacc-u", "login")
				},
				Config: acctest.FakeConfig(f, ``),
				Check:  dsmRoles(f, "user", "tfacc-u", "login"),
			},
		},
	})
}

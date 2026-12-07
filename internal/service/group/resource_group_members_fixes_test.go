package group_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// A members set that is known but holds a member known only at apply (a
// user created in the same apply, referenced by its computed id) plans and
// applies.
func TestGroupMembersUnknownMember(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_user" "u" {
  name                = "tfacc-new"
  password_wo         = "Tf#unknown-at-plan"
  password_wo_version = 1
  deletion_protection = false
}

resource "synology_group_members" "test" {
  group   = "tfacc-g"
  members = [synology_user.u.id, "tfacc-a"]
}
`),
			Check: dsmMembers(f, "tfacc-g", "tfacc-a", "tfacc-new"),
		}},
	})
}

// With a member known only at apply, the plan still refuses what the known
// members show (guest in administrators), and the apply checks the rest.
func TestGroupMembersUnknownMemberRefusals(t *testing.T) {
	t.Parallel()

	f := membersFake(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})

	cfg := func(members string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "late" {
  input = "tfacc-a"
}

resource "synology_group_members" "test" {
  group   = "administrators"
  members = [%s]
}
`, members))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      cfg(fmt.Sprintf(`"admin", %q, "guest", terraform_data.late.output`, f.Username)),
				ExpectError: regexp.MustCompile(`guest is never an administrator`),
			},
			{
				// The provider's own account is missing: refused at apply,
				// once the set is known.
				Config:      cfg(`"admin", terraform_data.late.output`),
				ExpectError: regexp.MustCompile(`administrators must keep`),
			},
		},
	})

	if f.Calls("SYNO.Core.Group.Member.change") != 0 {
		t.Fatal("a membership change was sent for a refused configuration")
	}
}

// With a member known only at apply, "administrators must keep" waits for
// the apply: the member not known yet may be the provider's own account.
func TestGroupMembersUnknownMemberKeptAccount(t *testing.T) {
	t.Parallel()

	f := membersFake(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "late" {
  input = %q
}

resource "synology_group_members" "test" {
  group   = "administrators"
  members = ["admin", terraform_data.late.output]
}
`, f.Username)),
			Check: dsmMembers(f, "administrators", "admin", f.Username),
		}},
	})
}

// A member deleted and created again under the same name outside Terraform
// (new uid; DSM took the old user out of the group) is not added back as an
// in-place update: the refresh forgets the membership with a warning, and
// the plan shows creating it, bound to the new uid.
func TestGroupMembersReplacedMember(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-b"),
				Check:  resource.TestCheckResourceAttr("synology_group_members.test", "member_uids.tfacc-a", "1100"),
			},
			{
				PreConfig: func() { f.ReplaceUser("tfacc-a") },
				Config:    membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_group_members.test", plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmMembers(f, "tfacc-g", "tfacc-a", "tfacc-b"),
					resource.TestCheckResourceAttrWith("synology_group_members.test", "member_uids.tfacc-a", func(v string) error {
						if v == "1100" {
							return fmt.Errorf("member_uids still holds the old user's uid")
						}

						return nil
					}),
				),
			},
		},
	})
}

// A member replaced between the plan and the apply: the apply refuses
// instead of adding the new user in a plan made for the old one.
func TestGroupMembersMemberReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: membersConfig(f, "tfacc-g", "tfacc-a")},
			{
				// The plan reads the user list once, the apply again.
				PreConfig:   func() { f.ReplaceUserOnRead(2, "tfacc-a") },
				Config:      membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-b"),
				ExpectError: regexp.MustCompile(`(?s)User was replaced outside Terraform.*"tfacc-a"`),
			},
		},
	})

	if got := f.Members("tfacc-g"); len(got) != 0 {
		t.Fatalf("members %v; nothing may be written", got)
	}
}

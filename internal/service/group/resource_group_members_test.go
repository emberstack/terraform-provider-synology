package group_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// membersFake is a fake DSM with a tfacc- group and three tfacc- users.
func membersFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-g", "gid": 65600, "description": ""})

	for i, n := range []string{"tfacc-a", "tfacc-b", "tfacc-c"} {
		f.Users = append(f.Users, map[string]any{"name": n, "uid": 1100 + i, "description": "", "email": "", "expired": "normal"})
	}

	return f
}

func membersConfig(f *dsmfake.Fake, group string, members ...string) string {
	quoted := make([]string, len(members))
	for i, m := range members {
		quoted[i] = fmt.Sprintf("%q", m)
	}

	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_group_members" "test" {
  group   = %q
  members = [%s]
}
`, group, strings.Join(quoted, ", ")))
}

func dsmMembers(f *dsmfake.Fake, group string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Members(group); !slices.Equal(got, want) {
			return fmt.Errorf("DSM members of %s = %v, want %v", group, got, want)
		}

		return nil
	}
}

// createPlanned is a step that finds the resource absent from state: the plan
// creates it, instead of replacing one saved as tainted.
func createPlanned(config string) resource.TestStep {
	return resource.TestStep{
		Config:             config,
		PlanOnly:           true,
		ExpectNonEmptyPlan: true,
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PostApplyPreRefresh: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("synology_group_members.test", plancheck.ResourceActionCreate),
			},
		},
	}
}

func TestGroupMembersLifecycle(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves the members in DSM.
		CheckDestroy: dsmMembers(f, "tfacc-g", "tfacc-b", "tfacc-c"),
		Steps: []resource.TestStep{
			{
				Config: membersConfig(f, "tfacc-g", "tfacc-a"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_group_members.test", "id", "tfacc-g"),
					resource.TestCheckResourceAttr("synology_group_members.test", "group_gid", "65600"),
					resource.TestCheckResourceAttr("synology_group_members.test", "members.#", "1"),
					dsmMembers(f, "tfacc-g", "tfacc-a"),
				),
			},
			{
				// The plan of a member change still knows the group's gid.
				Config: membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue("synology_group_members.test", tfjsonpath.New("group_gid"), knownvalue.Int64Exact(65600)),
				}},
				Check: dsmMembers(f, "tfacc-g", "tfacc-a", "tfacc-b"),
			},
			{
				// One change adds and removes.
				Config: membersConfig(f, "tfacc-g", "tfacc-b", "tfacc-c"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmMembers(f, "tfacc-g", "tfacc-b", "tfacc-c"),
					func(*terraform.State) error {
						if got := f.Calls("SYNO.Core.Group.Member.change"); got != 3 {
							return fmt.Errorf("%d change calls, want 3", got)
						}
						return nil
					},
				),
			},
			{
				ResourceName:      "synology_group_members.test",
				ImportState:       true,
				ImportStateId:     "tfacc-g",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_group_members.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// A new resource never removes members the group already has; an import
// shows them in the plan instead.
func TestGroupMembersCreateNeverRemovesExistingMembers(t *testing.T) {
	t.Parallel()

	f := membersFake(t)
	f.SetMembers("tfacc-g", "tfacc-c")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      membersConfig(f, "tfacc-g", "tfacc-a"),
				ExpectError: regexp.MustCompile(`(?s)already has "tfacc-c".*import`),
			},
			{
				// Listing the existing member as well takes the group over.
				Config: membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-c"),
				Check:  dsmMembers(f, "tfacc-g", "tfacc-a", "tfacc-c"),
			},
		},
	})
}

// A name DSM has no user or group for is refused before anything is sent, and
// nothing is saved.
func TestGroupMembersUnknownUserIsRefused(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-nobody"),
				ExpectError: regexp.MustCompile(`No such user`),
			},
			createPlanned(membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-nobody")),
			{
				Config:      membersConfig(f, "tfacc-missing", "tfacc-a"),
				ExpectError: regexp.MustCompile(`No such group`),
			},
		},
	})

	if f.Calls("SYNO.Core.Group.Member.change") != 0 {
		t.Fatal("a change was sent for an unknown user or group")
	}
}

// A member added in DSM shows as drift and is removed.
func TestGroupMembersDriftIsCorrected(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: membersConfig(f, "tfacc-g", "tfacc-a")},
			{
				PreConfig: func() { f.SetMembers("tfacc-g", "tfacc-a", "tfacc-c") },
				Config:    membersConfig(f, "tfacc-g", "tfacc-a"),
				Check:     dsmMembers(f, "tfacc-g", "tfacc-a"),
			},
		},
	})
}

// A group deleted and created again outside Terraform: the membership of the
// old one is forgotten with a warning and the new one's is managed. The new
// group has no members (DSM drops them with the group), so the create the
// plan shows passes although the configuration no longer lists tfacc-b.
func TestGroupMembersReplacedGroup(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-b"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmMembers(f, "tfacc-g", "tfacc-a", "tfacc-b"),
					resource.TestCheckResourceAttr("synology_group_members.test", "group_gid", "65600"),
				),
			},
			{
				PreConfig: func() { f.ReplaceGroup("tfacc-g") },
				Config:    membersConfig(f, "tfacc-g", "tfacc-a"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_group_members.test", plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmMembers(f, "tfacc-g", "tfacc-a"),
					resource.TestCheckResourceAttr("synology_group_members.test", "group_gid", "65537"),
				),
			},
		},
	})
}

// A change made in DSM between the plan and the apply stops the apply instead
// of being overwritten unseen.
func TestGroupMembersChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: membersConfig(f, "tfacc-g", "tfacc-a")},
			{
				// The plan reads the members once; the apply reads them again.
				PreConfig:   func() { f.SetMembersOnRead(2, "tfacc-g", "tfacc-a", "tfacc-c") },
				Config:      membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-b"),
				ExpectError: regexp.MustCompile(`Members changed after the plan`),
			},
			{
				// The next plan shows the change and applies over it.
				Config: membersConfig(f, "tfacc-g", "tfacc-a", "tfacc-b"),
				Check:  dsmMembers(f, "tfacc-g", "tfacc-a", "tfacc-b"),
			},
		},
	})
}

// A change whose reply is lost is read back, never sent again: DSM shows it,
// so the apply succeeds with a warning.
func TestGroupMembersLostReply(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { f.FailAfterOnce("SYNO.Core.Group.Member.change", 100) },
				Config:    membersConfig(f, "tfacc-g", "tfacc-a"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmMembers(f, "tfacc-g", "tfacc-a"),
					func(*terraform.State) error {
						if got := f.Calls("SYNO.Core.Group.Member.change"); got != 1 {
							return fmt.Errorf("%d change calls, want 1", got)
						}
						return nil
					},
				),
			},
		},
	})
}

// A change DSM refuses saves what DSM shows, so the next plan tries again.
func TestGroupMembersRefusedChange(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: membersConfig(f, "tfacc-g", "tfacc-a")},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.Group.Member.change", 3205) },
				Config:      membersConfig(f, "tfacc-g", "tfacc-b"),
				ExpectError: regexp.MustCompile(`3205`),
			},
			{
				Config:             membersConfig(f, "tfacc-g", "tfacc-b"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// A create DSM refuses saves nothing: the group still has the members it had.
func TestGroupMembersCreateRefusalSavesNothing(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.Group.Member.change", 3205) },
				Config:      membersConfig(f, "tfacc-g", "tfacc-a"),
				ExpectError: regexp.MustCompile(`Creating DSM group members`),
			},
			createPlanned(membersConfig(f, "tfacc-g", "tfacc-a")),
		},
	})
}

// A create DSM accepts but does not show is saved, as tainted: DSM may still
// apply it.
func TestGroupMembersCreateNotShownIsSaved(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.Group.Member.change") },
				Config:      membersConfig(f, "tfacc-g", "tfacc-a"),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{
				Config:             membersConfig(f, "tfacc-g", "tfacc-a"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("synology_group_members.test", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
			},
		},
	})
}

// DSM answers a members list with 3202 while it applies another change to
// local accounts, such as a user created in parallel; the read is asked
// again.
func TestGroupMembersBusyReadIsRetried(t *testing.T) {
	t.Parallel()

	f := membersFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: func() {
				f.FailOnce("SYNO.Core.Group.Member.list", 3202)
				f.FailOnce("SYNO.Core.Group.Member.list", 3202)
			},
			Config: membersConfig(f, "tfacc-g", "tfacc-a"),
			Check:  dsmMembers(f, "tfacc-g", "tfacc-a"),
		}},
	})
}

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

package group_test

import (
	"errors"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func groupConfig(f *dsmfake.Fake, name, description string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_group" "test" {
  name                = %q
  description         = %q
  deletion_protection = false
}
`, name, description))
}

func groupGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.Group(name) != nil {
			return fmt.Errorf("group %s still exists", name)
		}

		return nil
	}
}

func TestGroupLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             groupGone(f, "tfacc-one"),
		Steps: []resource.TestStep{
			{
				Config: groupConfig(f, "tfacc-one", "first"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_group.test", "id", "tfacc-one"),
					resource.TestCheckResourceAttr("synology_group.test", "description", "first"),
					resource.TestCheckResourceAttrSet("synology_group.test", "gid"),
				),
			},
			{
				// Clearing the description must send an empty string.
				Config: groupConfig(f, "tfacc-one", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_group.test", "description", ""),
					func(*terraform.State) error {
						if got := f.Group("tfacc-one")["description"]; got != "" {
							return fmt.Errorf("DSM description = %v", got)
						}
						return nil
					},
				),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_group" "test" {
  name                = "tfacc-one"
  deletion_protection = false
}
`),
				PlanOnly: true,
			},
			{
				// An imported group is protected.
				ResourceName:            "synology_group.test",
				ImportState:             true,
				ImportStateId:           "tfacc-one",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["deletion_protection"]; got != "true" {
						return fmt.Errorf("imported deletion_protection = %s, want true", got)
					}
					return nil
				},
			},
			{
				// So a configuration that leaves it at its default imports
				// without changes.
				Config: acctest.FakeConfig(f, `
resource "synology_group" "test" {
  name = "tfacc-one"
}
`),
				ResourceName:    "synology_group.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})

}

func TestGroupCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Groups = []map[string]any{{"name": "tfacc-taken", "gid": 2000, "description": "someone else's"}}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      groupConfig(f, "tfacc-taken", "mine"),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+local\s+group.*import`),
		}},
	})

	if f.Calls("SYNO.Core.Group.create") != 0 {
		t.Fatal("a create was sent for an existing group")
	}

	if got := f.Group("tfacc-taken")["description"]; got != "someone else's" {
		t.Fatalf("the existing group was changed: %v", got)
	}
}

func TestGroupRenameIsRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: groupConfig(f, "tfacc-before", "x")},
			{
				Config:      groupConfig(f, "tfacc-after", "x"),
				ExpectError: regexp.MustCompile(`Renaming a group is not supported`),
			},
		},
	})
}

func TestGroupDeletedOutsideTerraformIsRecreated(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: groupConfig(f, "tfacc-gone", "x")},
			{
				PreConfig:          func() { f.RemoveGroup("tfacc-gone") },
				Config:             groupConfig(f, "tfacc-gone", "x"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// groupHoldsNothing fails, naming each one, when DSM holds delegated roles,
// an FTP speed limit, an FTP rule or members for the group name.
func groupHoldsNothing(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var errs []error

		if got := f.Roles("group", name); got != "" {
			errs = append(errs, fmt.Errorf("group %s holds the roles %q", name, got))
		}

		if got := f.SpeedLimit("local_group", name, "FTP")["policy"]; got != "notexist" {
			errs = append(errs, fmt.Errorf("group %s has an FTP speed limit (policy %v)", name, got))
		}

		if got := f.AppRule("SYNO.FTP", "group", name); got != "" {
			errs = append(errs, fmt.Errorf("group %s has the FTP rule %q", name, got))
		}

		if got := f.Members(name); len(got) > 0 {
			errs = append(errs, fmt.Errorf("group %s has the members %v", name, got))
		}

		return errors.Join(errs...)
	}
}

// A group deleted by Terraform or in DSM takes with it what DSM drops with a
// deleted group, so one created again under the same name starts with
// nothing: no roles, speed limit, application rule or members.
func TestGroupDeleteDropsWhatDSMDrops(t *testing.T) {
	t.Parallel()

	for name, inDSM := range map[string]bool{"destroyed": false, "deleted_in_DSM": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.Users = append(f.Users, map[string]any{"name": "tfacc-a", "uid": 1100, "description": "", "email": "", "expired": "normal"})

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: groupConfig(f, "tfacc-x", "x")},
					{
						PreConfig: func() {
							f.SetRoles("group", "tfacc-x", "service")
							f.SetSpeedLimit("local_group", "tfacc-x", "FTP", "enabled", 5, 5)
							f.SetAppRule("SYNO.FTP", "group", "tfacc-x", nil, []string{"0.0.0.0"})
							f.SetMembers("tfacc-x", "tfacc-a")

							if inDSM {
								f.RemoveGroup("tfacc-x")
							}
						},
						// Terraform deletes the group, or forgets the one
						// deleted in DSM.
						Config: acctest.FakeConfig(f, ``),
						Check:  groupGone(f, "tfacc-x"),
					},
					{
						Config: groupConfig(f, "tfacc-x", "x"),
						Check:  groupHoldsNothing(f, "tfacc-x"),
					},
				},
			})
		})
	}
}

func TestGroupReplacedOutsideTerraformIsAnError(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: groupConfig(f, "tfacc-swapped", "x")},
			{
				PreConfig:   func() { f.ReplaceGroup("tfacc-swapped") },
				Config:      groupConfig(f, "tfacc-swapped", "x"),
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// Let the post-test destroy find the group it recorded.
				PreConfig: func() { f.RemoveGroup("tfacc-swapped") },
				Config:    groupConfig(f, "tfacc-swapped", "x"),
			},
		},
	})
}

// A create whose reply was lost although DSM acted is read back and saved as
// tainted, never sent again. The post-test destroy only removes the group if
// it was saved.
func TestGroupCreateWithLostReplyIsNotResent(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             groupGone(f, "tfacc-lost"),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.Group.create", 117) },
				Config:      groupConfig(f, "tfacc-lost", "x"),
				ExpectError: regexp.MustCompile(`DSM group created, but the reply was lost`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.Group.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// A create DSM refused saves nothing, even when a group of that name exists
// afterwards: it belongs to someone else.
func TestGroupCreateRefusalSavesNothing(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.Group.create", 105) },
				Config:      groupConfig(f, "tfacc-refused", "x"),
				ExpectError: regexp.MustCompile(`Creating DSM group`),
			},
		},
	})

	if f.Group("tfacc-refused") == nil || f.Calls("SYNO.Core.Group.delete") != 0 {
		t.Fatal("the group was taken into state and deleted by the destroy")
	}
}

func TestGroupBuiltInIsNeverDeleted(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Groups = []map[string]any{{"name": "administrators", "gid": 101, "description": "System default admin group"}}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
import {
  to = synology_group.admins
  id = "administrators"
}

resource "synology_group" "admins" {
  name        = "administrators"
  description = "System default admin group"
}
`),
			},
			{
				Config:      acctest.FakeConfig(f, ``),
				ExpectError: regexp.MustCompile(`Built-in group is never deleted`),
			},
			{
				Config: acctest.FakeConfig(f, `
removed {
  from = synology_group.admins

  lifecycle {
    destroy = false
  }
}
`),
			},
		},
	})

	if f.Group("administrators") == nil {
		t.Fatal("administrators was deleted")
	}
}

// A name taken between the existence check and the create (DSM code 3206)
// belongs to someone else: the create fails and nothing enters state, so the
// destroy that follows leaves that group alone.
func TestGroupCreateRaceIsNotAdopted(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.Group.create", dsmgroup.CodeExists) },
				Config:      groupConfig(f, "tfacc-race", "x"),
				ExpectError: regexp.MustCompile(`(?s)appeared\s+in\s+DSM\s+while`),
			},
		},
	})

	if f.Group("tfacc-race") == nil || f.Calls("SYNO.Core.Group.delete") != 0 {
		t.Fatal("the other group was taken into state and deleted by the destroy")
	}
}

// A delete answered with "no such group" (3205) is done, not an error.
func TestGroupDeleteOfVanishedGroup(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             groupGone(f, "tfacc-vanish"),
		Steps: []resource.TestStep{
			{Config: groupConfig(f, "tfacc-vanish", "x")},
			{
				PreConfig: func() { f.FailAfterOnce("SYNO.Core.Group.delete", 3205) },
				Config:    groupConfig(f, "tfacc-vanish", "x"),
				Destroy:   true,
			},
		},
	})
}

// A group replaced outside Terraform can still be forgotten with a removed
// block, which never deletes it.
func TestGroupReplacedOutsideTerraformCanBeForgotten(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: groupConfig(f, "tfacc-swapped", "x")},
			{
				PreConfig: func() { f.ReplaceGroup("tfacc-swapped") },
				Config:    acctest.FakeConfig(f, "removed {\n  from = synology_group.test\n\n  lifecycle {\n    destroy = false\n  }\n}\n"),
			},
		},
	})

	if f.Group("tfacc-swapped") == nil || f.Calls("SYNO.Core.Group.delete") != 0 {
		t.Fatal("the replaced group was deleted")
	}
}

// A transient read error after an acknowledged create is read again within
// the budget, and the group is saved.
func TestGroupCreateReadBackRetriesTransientErrors(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             groupGone(f, "tfacc-busy"),
		Steps: []resource.TestStep{{
			PreConfig: func() {
				// The existence check passes; the first read-back is busy.
				f.FailOnce("SYNO.Core.Group.list", 0)
				f.FailOnce("SYNO.Core.Group.list", 117)
			},
			Config: groupConfig(f, "tfacc-busy", "x"),
			Check:  resource.TestCheckResourceAttrSet("synology_group.test", "gid"),
		}},
	})

	if n := f.Calls("SYNO.Core.Group.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// deletion_protection defaults to true, refuses a destroy at plan time, and
// changing it alone writes nothing to DSM.
func TestGroupDeletionProtection(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	protected := acctest.FakeConfig(f, `
resource "synology_group" "test" {
  name = "tfacc-kept"
}
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             groupGone(f, "tfacc-kept"),
		Steps: []resource.TestStep{
			{
				Config: protected,
				Check:  resource.TestCheckResourceAttr("synology_group.test", "deletion_protection", "true"),
			},
			{
				Config:      acctest.FakeConfig(f, ``),
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				Config: groupConfig(f, "tfacc-kept", ""),
				Check: func(*terraform.State) error {
					if f.Calls("SYNO.Core.Group.set") != 0 || f.Calls("SYNO.Core.Group.delete") != 0 {
						return fmt.Errorf("changing deletion_protection wrote to DSM")
					}
					return nil
				},
			},
		},
	})
}

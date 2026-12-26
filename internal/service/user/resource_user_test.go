package user_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func userConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_user\" \"test\" {\n"+body+"\n}\n")
}

func userGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.User(name) != nil {
			return fmt.Errorf("user %s still exists", name)
		}

		return nil
	}
}

func userPassword(f *dsmfake.Fake, name, password string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if !f.UserPassword(name, password) {
			return fmt.Errorf("DSM does not hold the configured password for %s", name)
		}

		return nil
	}
}

// noAttributeContains fails when any attribute in state carries value.
func noAttributeContains(value string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for address, rs := range s.RootModule().Resources {
			for key, v := range rs.Primary.Attributes {
				if strings.Contains(v, value) {
					return fmt.Errorf("%s.%s carries the password", address, key)
				}
			}
		}

		return nil
	}
}

func lastSetSends(f *dsmfake.Fake, key string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := slices.Contains(f.LastKeys("SYNO.Core.User.set"), key); got != want {
			return fmt.Errorf("last SYNO.Core.User.set carries %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func TestUserLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	// Record reply shapes, then prove no recording carries a password.
	shapes := t.TempDir()

	const first, second = "canary-pw-one", "canary-pw-two"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvRecordShapes, shapes)),
		CheckDestroy:             userGone(f, "tfacc-u"),
		Steps: []resource.TestStep{
			{
				Config: userConfig(f, `
  name                = "tfacc-u"
  description         = "first"
  email               = "u@example.com"
  password_wo         = "`+first+`"
  password_wo_version = 1
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "id", "tfacc-u"),
					resource.TestCheckResourceAttr("synology_user.test", "description", "first"),
					resource.TestCheckResourceAttr("synology_user.test", "email", "u@example.com"),
					resource.TestCheckResourceAttr("synology_user.test", "password_wo_version", "1"),
					resource.TestCheckResourceAttrSet("synology_user.test", "uid"),
					resource.TestCheckNoResourceAttr("synology_user.test", "password_wo"),
					noAttributeContains(first),
					userPassword(f, "tfacc-u", first),
				),
			},
			{
				// Clearing must send empty strings, and a set that does not
				// rotate must not carry a password at all.
				Config: userConfig(f, `
  name                = "tfacc-u"
  password_wo         = "`+first+`"
  password_wo_version = 1
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "description", ""),
					resource.TestCheckResourceAttr("synology_user.test", "email", ""),
					func(*terraform.State) error {
						u := f.User("tfacc-u")
						if u["description"] != "" || u["email"] != "" {
							return fmt.Errorf("DSM description = %v, email = %v", u["description"], u["email"])
						}
						return nil
					},
					lastSetSends(f, "password", false),
					lastSetSends(f, "description", true),
					lastSetSends(f, "email", true),
					userPassword(f, "tfacc-u", first),
				),
			},
			{
				Config: userConfig(f, `
  name                = "tfacc-u"
  password_wo         = "`+second+`"
  password_wo_version = 2
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "password_wo_version", "2"),
					lastSetSends(f, "password", true),
					userPassword(f, "tfacc-u", second),
					noAttributeContains(second),
				),
			},
			{
				// A changed password without a version change sends nothing.
				Config: userConfig(f, `
  name                = "tfacc-u"
  password_wo         = "ignored-until-the-version-changes"
  password_wo_version = 2
  deletion_protection = false
`),
				PlanOnly: true,
			},
			{
				ResourceName:            "synology_user.test",
				ImportState:             true,
				ImportStateId:           "tfacc-u",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password_wo_version", "deletion_protection"},
			},
			{
				// An imported user has no version and is protected, so this
				// configuration imports without changes.
				Config:          userConfig(f, `  name = "tfacc-u"`),
				ResourceName:    "synology_user.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})

	files, err := os.ReadDir(shapes)
	if err != nil {
		t.Fatal(err)
	}

	if len(files) == 0 {
		t.Fatal("no shape recordings were written, so the password check below proves nothing")
	}

	for _, file := range files {
		body, err := os.ReadFile(filepath.Join(shapes, file.Name())) //nolint:gosec // A recording this test wrote to its own temporary folder.
		if err != nil {
			t.Fatal(err)
		}

		if strings.Contains(string(body), "canary-pw") {
			t.Errorf("shape recording %s carries a password", file.Name())
		}
	}
}

func TestUserCreateNeedsPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      userConfig(f, `  name = "tfacc-nopw"`),
			ExpectError: regexp.MustCompile(`A password is required to create a user`),
		}},
	})

	if f.Calls("SYNO.Core.User.create") != 0 {
		t.Fatal("a create was sent without a password")
	}
}

func TestUserRotationNeedsPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: userConfig(f, `
  name                = "tfacc-rot"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`),
			},
			{
				Config: userConfig(f, `
  name                = "tfacc-rot"
  password_wo_version = 2
  deletion_protection = false
`),
				ExpectError: regexp.MustCompile(`password_wo_version without password_wo`),
			},
			{
				// A valid configuration again, for the post-test destroy.
				Config: userConfig(f, `
  name                = "tfacc-rot"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`),
			},
		},
	})
}

func TestUserCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Users = []map[string]any{{"name": "tfacc-taken", "uid": 1500, "description": "someone else's", "email": "", "expired": "normal"}}
	f.SetUserPassword("tfacc-taken", "theirs")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      userConfig(f, "  name = \"tfacc-taken\"\n  password_wo = \"mine\"\n  password_wo_version = 1"),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+local\s+user.*import`),
		}},
	})

	if f.Calls("SYNO.Core.User.create") != 0 || f.Calls("SYNO.Core.User.set") != 0 {
		t.Fatal("a write was sent for an existing user")
	}

	if !f.UserPassword("tfacc-taken", "theirs") {
		t.Fatal("the existing user's password was changed")
	}
}

func TestUserRenameIsRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: userConfig(f, `
  name                = "tfacc-before"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)},
			{
				Config: userConfig(f, `
  name                = "tfacc-after"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`),
				ExpectError: regexp.MustCompile(`Renaming a user is not supported`),
			},
		},
	})
}

func TestUserDeletionProtection(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             userGone(f, "tfacc-kept"),
		Steps: []resource.TestStep{
			{
				Config: userConfig(f, `
  name        = "tfacc-kept"
  password_wo = "pw"
  password_wo_version = 1
`),
				Check: resource.TestCheckResourceAttr("synology_user.test", "deletion_protection", "true"),
			},
			{
				Config:      acctest.FakeConfig(f, ``),
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				Config: userConfig(f, `
  name                = "tfacc-kept"
  deletion_protection = false
`),
				Check: func(*terraform.State) error {
					if f.User("tfacc-kept") == nil {
						return fmt.Errorf("the protected user was deleted")
					}
					return nil
				},
			},
		},
	})
}

// A name taken between the existence check and the create (DSM code 3107)
// belongs to someone else: nothing enters state, even though a user with that
// name exists afterwards.
func TestUserCreateRaceIsNotAdopted(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := userConfig(f, `
  name                = "tfacc-race"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.User.create", dsmuser.CodeExists) },
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)appeared\s+in\s+DSM\s+while`),
			},
			{
				// State is empty, so Terraform plans a plain create, not the
				// replacement a saved, tainted user would get.
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("synology_user.test", plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})

	if n := f.Calls("SYNO.Core.User.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// priorNull fails unless the plan's prior state holds address with attribute
// null.
type priorNull struct{ address, attribute string }

func (p priorNull) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	if req.Plan.PriorState == nil || req.Plan.PriorState.Values == nil || req.Plan.PriorState.Values.RootModule == nil {
		resp.Error = fmt.Errorf("the plan has no prior state")
		return
	}

	for _, r := range req.Plan.PriorState.Values.RootModule.Resources {
		if r.Address == p.address {
			if v := r.AttributeValues[p.attribute]; v != nil {
				resp.Error = fmt.Errorf("%s.%s is %v in state, want null", p.address, p.attribute, v)
			}

			return
		}
	}

	resp.Error = fmt.Errorf("%s is not in state", p.address)
}

// A create whose outcome is unknown is re-read, saved and reported, never sent
// again. The write carried the password but returned an error, so the user is
// saved without a password version: once untainted, it gets its password again.
func TestUserCreateWithLostReplyIsNotResent(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             userGone(f, "tfacc-lost"),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { f.FailAfterOnce("SYNO.Core.User.create", 117) },
				Config: userConfig(f, `
  name                = "tfacc-lost"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`),
				ExpectError: regexp.MustCompile(`DSM user created, but the reply was lost`),
			},
			{
				// Saved with the error, the user is tainted: the next plan
				// replaces it.
				Config: userConfig(f, `
  name                = "tfacc-lost"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("synology_user.test", plancheck.ResourceActionDestroyBeforeCreate),
						priorNull{"synology_user.test", "password_wo_version"},
					},
				},
			},
		},
	})

	if n := f.Calls("SYNO.Core.User.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// A password write DSM did not acknowledge keeps the prior version, so the
// next apply sends it again.
func TestUserFailedRotationKeepsVersion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(password string, version int) string {
		return userConfig(f, fmt.Sprintf(`
  name                = "tfacc-retry"
  password_wo         = %q
  password_wo_version = %d
  deletion_protection = false
`, password, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("pw-one", 1)},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.User.set", 105) },
				Config:      config("pw-two", 2),
				ExpectError: regexp.MustCompile(`(?s)Updating DSM user.*The password may not have changed`),
			},
			{
				Config:             config("pw-two", 2),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config("pw-two", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "password_wo_version", "2"),
					userPassword(f, "tfacc-retry", "pw-two"),
				),
			},
		},
	})
}

// A rotation whose reply was lost may have reached DSM or not: the password
// cannot be read back, so the prior version stays and the next apply sends it
// again.
func TestUserRotationWithLostReplyKeepsVersion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(password string, version int) string {
		return userConfig(f, fmt.Sprintf(`
  name                = "tfacc-rotlost"
  password_wo         = %q
  password_wo_version = %d
  deletion_protection = false
`, password, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("pw-one", 1)},
			{
				PreConfig:   func() { f.LoseReplyOnce("SYNO.Core.User.set") },
				Config:      config("pw-two", 2),
				ExpectError: regexp.MustCompile(`The password may not have changed`),
			},
			{
				Config: config("pw-two", 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_user.test", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "password_wo_version", "2"),
					userPassword(f, "tfacc-rotlost", "pw-two"),
					func(*terraform.State) error {
						if got := f.Calls("SYNO.Core.User.set"); got != 2 {
							return fmt.Errorf("%d set calls, want 2", got)
						}
						return nil
					},
				),
			},
		},
	})
}

// Taking password_wo and its version out of the configuration sends no
// password. When the reply to another change in that apply is lost although
// DSM made the change, state still takes the planned version, null.
func TestUserVersionRemovedWithLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: userConfig(f, `
  name                = "tfacc-unversioned"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)},
			{
				PreConfig: func() { f.LoseReplyOnce("SYNO.Core.User.set") },
				Config: userConfig(f, `
  name                = "tfacc-unversioned"
  description         = "changed"
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "description", "changed"),
					resource.TestCheckNoResourceAttr("synology_user.test", "password_wo_version"),
					userPassword(f, "tfacc-unversioned", "pw"),
				),
			},
		},
	})
}

// A read-back that fails after the user was seen, but not as configured,
// reports the failed read and saves the user: the post-test destroy only
// removes it if it was saved.
func TestUserCreateReadBackFailure(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             userGone(f, "tfacc-unread"),
		Steps: []resource.TestStep{{
			PreConfig: func() {
				// The first list is the existence check, the second the first
				// read-back, which shows the account enabled. The third fails.
				f.SetUserFlagOnRead(2, "tfacc-unread", "expired", dsmuser.ExpiredNormal)
				f.FailOnce("SYNO.Core.User.list", 0)
				f.FailOnce("SYNO.Core.User.list", 0)
				f.FailOnce("SYNO.Core.User.list", 105)
			},
			Config: userConfig(f, `
  name                = "tfacc-unread"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
  disabled            = true
`),
			ExpectError: regexp.MustCompile(`Reading DSM user after create`),
		}},
	})
}

func TestUserDeletedOutsideTerraformIsRecreated(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := userConfig(f, `
  name                = "tfacc-gone"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { f.RemoveUser("tfacc-gone") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// userHoldsNothing fails, naming each one, when DSM holds delegated roles, an
// FTP speed limit, an FTP rule, membership of tfacc-g or an rsync account for
// the user name.
func userHoldsNothing(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var errs []error

		if got := f.Roles("user", name); got != "" {
			errs = append(errs, fmt.Errorf("user %s holds the roles %q", name, got))
		}

		if got := f.SpeedLimit("local_user", name, "FTP")["policy"]; got != "notexist" {
			errs = append(errs, fmt.Errorf("user %s has an FTP speed limit (policy %v)", name, got))
		}

		if got := f.AppRule("SYNO.FTP", "user", name); got != "" {
			errs = append(errs, fmt.Errorf("user %s has the FTP rule %q", name, got))
		}

		if slices.Contains(f.Members("tfacc-g"), name) {
			errs = append(errs, fmt.Errorf("user %s is a member of tfacc-g", name))
		}

		if slices.Contains(f.RsyncAccounts(), name) {
			errs = append(errs, fmt.Errorf("user %s has an rsync account", name))
		}

		return errors.Join(errs...)
	}
}

// A user deleted by Terraform or in DSM takes with it what DSM drops with a
// deleted user, so one created again under the same name starts with
// nothing: no roles, speed limit, application rule, group membership or
// rsync account.
func TestUserDeleteDropsWhatDSMDrops(t *testing.T) {
	t.Parallel()

	for name, inDSM := range map[string]bool{"destroyed": false, "deleted_in_DSM": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.Groups = append(f.Groups, map[string]any{"name": "tfacc-g", "gid": 65600, "description": ""})

			config := userConfig(f, `
  name                = "tfacc-x"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: config},
					{
						PreConfig: func() {
							f.SetRoles("user", "tfacc-x", "service")
							f.SetSpeedLimit("local_user", "tfacc-x", "FTP", "enabled", 5, 5)
							f.SetAppRule("SYNO.FTP", "user", "tfacc-x", nil, []string{"0.0.0.0"})
							f.SetMembers("tfacc-g", "tfacc-x")
							f.AddRsyncAccount("tfacc-x")

							if inDSM {
								f.RemoveUser("tfacc-x")
							}
						},
						// Terraform deletes the user, or forgets the one
						// deleted in DSM.
						Config: acctest.FakeConfig(f, ``),
						Check:  userGone(f, "tfacc-x"),
					},
					{
						Config: config,
						Check:  userHoldsNothing(f, "tfacc-x"),
					},
				},
			})
		})
	}
}

func TestUserReplacedOutsideTerraformIsAnError(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := userConfig(f, `
  name                = "tfacc-swapped"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { f.ReplaceUser("tfacc-swapped") },
				Config:      config,
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// Let the post-test destroy find the user it recorded.
				PreConfig: func() { f.RemoveUser("tfacc-swapped") },
				Config:    config,
			},
		},
	})
}

func TestUserEmptyPasswordIsRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(password string, version int) string {
		return userConfig(f, fmt.Sprintf(`
  name                = "tfacc-empty"
  password_wo         = %q
  password_wo_version = %d
  deletion_protection = false
`, password, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      config("", 1),
				ExpectError: regexp.MustCompile(`A password is required to create a user`),
			},
			{Config: config("pw", 1)},
			{
				Config:      config("", 2),
				ExpectError: regexp.MustCompile(`password_wo_version changed, but password_wo is not set`),
			},
			{
				// Before the post-test destroy: DSM still holds the real
				// password.
				Config: config("pw", 1),
				Check:  userPassword(f, "tfacc-empty", "pw"),
			},
		},
	})
}

// A tainted user keeps its deletion protection, so Terraform does not
// replace it; removing it in DSM is one of the exits the error names.
func TestUserTaintedAndProtectedIsNotReplaced(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	protected := userConfig(f, `
  name        = "tfacc-tainted"
  password_wo = "pw"
  password_wo_version = 1
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             userGone(f, "tfacc-tainted"),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.User.create", 117) },
				Config:      protected,
				ExpectError: regexp.MustCompile(`(?s)Deletion\s+protection\s+stops\s+Terraform\s+from\s+replacing\s+it`),
			},
			{
				Config:      protected,
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				PreConfig: func() {
					if f.Calls("SYNO.Core.User.delete") != 0 {
						t.Error("the tainted, protected user was deleted")
					}
					f.RemoveUser("tfacc-tainted")
				},
				Config: protected,
				Check:  userPassword(f, "tfacc-tainted", "pw"),
			},
			{
				Config: userConfig(f, `
  name                = "tfacc-tainted"
  deletion_protection = false
`),
			},
		},
	})
}

// Any other refusal saves nothing either, and does not read the user back.
func TestUserCreateRefusalSavesNothing(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := userConfig(f, `
  name                = "tfacc-refused"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.User.create", 105) },
				Config:      config,
				ExpectError: regexp.MustCompile(`DSM error 105`),
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("synology_user.test", plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// A delete answered with "no such user" (3101) is done, not an error.
func TestUserDeleteOfVanishedUser(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := userConfig(f, `
  name                = "tfacc-vanish"
  password_wo         = "pw"
  password_wo_version = 1
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             userGone(f, "tfacc-vanish"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { f.FailAfterOnce("SYNO.Core.User.delete", dsmuser.CodeDeleteNotFound) },
				Config:    config,
				Destroy:   true,
			},
		},
	})
}

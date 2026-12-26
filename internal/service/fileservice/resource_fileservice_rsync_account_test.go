package fileservice_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	accountType    = "synology_fileservice_rsync_account"
	accountAddress = accountType + ".test"
	apiAccount     = "SYNO.Core.FileServ.Rsync.Account"
)

func accountConfig(f *dsmfake.Fake, user string, version int) string {
	return config(f, accountType, fmt.Sprintf("  user = %q\n  password_wo = \"pw-%d\"\n  password_wo_version = %d\n", user, version, version))
}

func withUser(f *dsmfake.Fake, name string, uid int) {
	f.Users = append(f.Users, map[string]any{"name": name, "uid": uid, "description": "", "email": "", "expired": "normal"})
}

func accounts(f *dsmfake.Fake, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.RsyncAccounts(); !slices.Equal(got, want) {
			return fmt.Errorf("rsync accounts %v, want %v", got, want)
		}

		return nil
	}
}

// removedAccount drops the account from the configuration: deleted in DSM, or
// only forgotten.
func removedAccount(f *dsmfake.Fake, destroy bool) string {
	return acctest.FakeConfig(f, fmt.Sprintf("removed {\n  from = %s\n  lifecycle {\n    destroy = %v\n  }\n}\n", accountAddress, destroy))
}

func TestFileServiceRsyncAccountLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             accounts(f),
		Steps: []resource.TestStep{
			{
				Config: accountConfig(f, "tfacc-r", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					accounts(f, "tfacc-r"),
					resource.TestCheckResourceAttr(accountAddress, "id", "tfacc-r"),
					resource.TestCheckResourceAttr(accountAddress, "uid", "1030"),
					resource.TestCheckResourceAttr(accountAddress, "password_wo_version", "1"),
					resource.TestCheckNoResourceAttr(accountAddress, "password_wo"),
					sent(f, apiAccount+".create", "name", "password"),
				),
			},
			{
				ResourceName: accountAddress, ImportState: true, ImportStateId: "tfacc-r", ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"password_wo_version"},
			},
			{
				Config:       config(f, accountType, `  user = "tfacc-r"`),
				ResourceName: accountAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// A new version sends the password again.
				Config: accountConfig(f, "tfacc-r", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					calls(f, apiAccount+".set", 1),
					resource.TestCheckResourceAttr(accountAddress, "password_wo_version", "2"),
				),
			},
			{
				// Deleted outside Terraform: created again.
				PreConfig: func() { f.RemoveRsyncAccount("tfacc-r") },
				Config:    accountConfig(f, "tfacc-r", 2),
				Check:     resource.ComposeAggregateTestCheckFunc(accounts(f, "tfacc-r"), calls(f, apiAccount+".create", 2)),
			},
			{
				Config:      accountConfig(f, "tfacc-other", 2),
				ExpectError: regexp.MustCompile(`Changing the user of an rsync account is not supported`),
			},
		},
	})
}

func TestFileServiceRsyncAccountRefusals(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		setup func(f *dsmfake.Fake)
		body  string
		want  string
	}{
		"exists":        {func(f *dsmfake.Fake) { withUser(f, "tfacc-r", 1030); f.AddRsyncAccount("tfacc-r") }, "", `already has an rsync account for "tfacc-r"`},
		"no user":       {nil, "", `no local user named "tfacc-r"`},
		"no password":   {func(f *dsmfake.Fake) { withUser(f, "tfacc-r", 1030) }, "  user = \"tfacc-r\"\n", `A password is required`},
		"version only":  {nil, "  user = \"tfacc-r\"\n  password_wo_version = 1\n", `password_wo_version without password_wo`},
		"password only": {nil, "  user = \"tfacc-r\"\n  password_wo = \"x\"\n", `Missing password_wo_version`},
		"refused": {func(f *dsmfake.Fake) {
			withUser(f, "tfacc-r", 1030)
			f.FailOnce(apiAccount+".create", 120)
		}, "", `Creating DSM rsync account`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.setup != nil {
				tc.setup(f)
			}

			body := tc.body
			cfg := accountConfig(f, "tfacc-r", 1)
			if body != "" {
				cfg = config(f, accountType, body)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: cfg, ExpectError: regexp.MustCompile(tc.want)}},
			})

			want := 0
			if name == "refused" {
				want = 1
			}

			if n := f.Calls(apiAccount + ".create"); n != want {
				t.Errorf("%d create calls, want %d", n, want)
			}
		})
	}
}

// DSM takes a password of any length, an empty one included.
func TestFileServiceRsyncAccountAnyPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)

	password := func(value string, version int) string {
		return config(f, accountType, fmt.Sprintf("  user = \"tfacc-r\"\n  password_wo = %q\n  password_wo_version = %d\n", value, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: password(strings.Repeat("x", 128), 1)},
			{Config: password("", 2)},
		},
	})

	if n := f.Calls(apiAccount + ".set"); n != 1 {
		t.Errorf("%d set calls, want 1", n)
	}
}

// An account that appears between the read and the create (DSM answers
// 6706) is someone else's: nothing is saved.
func TestFileServiceRsyncAccountCreateRace(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)
	f.FailOnce(apiAccount+".create", 6706)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      accountConfig(f, "tfacc-r", 1),
			ExpectError: regexp.MustCompile(`appeared\s+in\s+DSM\s+while`),
		}},
	})
}

// A create whose reply is lost reads DSM once: the account it finds is saved
// tainted, with an error, and the create is not sent again.
func TestFileServiceRsyncAccountLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)
	f.FailAfterOnce(apiAccount+".create", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      accountConfig(f, "tfacc-r", 1),
			ExpectError: regexp.MustCompile(`created, but the reply was lost`),
		}},
	})

	if n := f.Calls(apiAccount + ".create"); n != 1 {
		t.Errorf("%d create calls; a create is never sent twice", n)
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

// A create whose reply was lost carried the password, but returned an
// error: the account is saved tainted without a password version, so an
// untainted account gets its password again.
func TestFileServiceRsyncAccountLostReplyKeepsNoVersion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)
	f.FailAfterOnce(apiAccount+".create", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      accountConfig(f, "tfacc-r", 1),
				ExpectError: regexp.MustCompile(`created, but the reply was lost`),
			},
			{
				Config:             accountConfig(f, "tfacc-r", 1),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{priorNull{accountAddress, "password_wo_version"}},
				},
			},
		},
	})
}

// A password write DSM did not acknowledge keeps the prior version, so the
// next apply sends it again.
func TestFileServiceRsyncAccountPasswordNotAcknowledged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: accountConfig(f, "tfacc-r", 1)},
			{
				PreConfig:   func() { f.FailOnce(apiAccount+".set", 120) },
				Config:      accountConfig(f, "tfacc-r", 2),
				ExpectError: regexp.MustCompile(`The password may not have changed`),
			},
			{
				Config: accountConfig(f, "tfacc-r", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					calls(f, apiAccount+".set", 2),
					resource.TestCheckResourceAttr(accountAddress, "password_wo_version", "2"),
				),
			},
		},
	})
}

// A user deleted and created again outside Terraform has another uid, and
// DSM deleted the old user's account: when someone gave the new user an
// account, the provider refuses to touch it.
func TestFileServiceRsyncAccountReplacedUser(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: accountConfig(f, "tfacc-r", 1)},
			{
				PreConfig: func() {
					f.ReplaceUser("tfacc-r")
					f.AddRsyncAccount("tfacc-r")
				},
				Config:      accountConfig(f, "tfacc-r", 1),
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// Forget it, so the destroy leaves it alone.
				Config: removedAccount(f, false),
			},
		},
	})

	if got := f.RsyncAccounts(); !slices.Equal(got, []string{"tfacc-r"}) {
		t.Errorf("rsync accounts %v; the replaced user's account must stay", got)
	}
}

// A user replaced between the plan and the apply has another uid: Update and
// Delete find an account that is not the one in state, and leave it alone.
func TestFileServiceRsyncAccountReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		config func(f *dsmfake.Fake) string
		write  string
	}{
		"update": {func(f *dsmfake.Fake) string { return accountConfig(f, "tfacc-r", 2) }, apiAccount + ".set"},
		"delete": {func(f *dsmfake.Fake) string { return removedAccount(f, true) }, apiAccount + ".delete"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			withUser(f, "tfacc-r", 1030)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: accountConfig(f, "tfacc-r", 1)},
					{
						// The plan reads the user and the account once.
						PreConfig: func() {
							f.ReplaceUserOnRead(2, "tfacc-r")
							f.AddRsyncAccountOnRead(2, "tfacc-r")
						},
						Config:      tc.config(f),
						ExpectError: regexp.MustCompile(`replaced\s+outside\s+Terraform`),
					},
					{
						// Forget it, so the destroy leaves it alone.
						Config: removedAccount(f, false),
					},
				},
			})

			if got := f.RsyncAccounts(); !slices.Equal(got, []string{"tfacc-r"}) {
				t.Errorf("rsync accounts %v; the replaced user's account must stay", got)
			}

			if n := f.Calls(tc.write); n != 0 {
				t.Errorf("%d %s calls for an account Terraform does not manage", n, tc.write)
			}
		})
	}
}

// An account deleted between the plan and the update is not written: the next
// plan creates it again.
func TestFileServiceRsyncAccountDeletedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             accounts(f),
		Steps: []resource.TestStep{
			{Config: accountConfig(f, "tfacc-r", 1)},
			{
				// DSM deletes a user's rsync account with the user.
				PreConfig:   func() { f.ReplaceUserOnRead(2, "tfacc-r") },
				Config:      accountConfig(f, "tfacc-r", 2),
				ExpectError: regexp.MustCompile(`deleted\s+outside\s+Terraform`),
			},
			{
				Config: accountConfig(f, "tfacc-r", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					accounts(f, "tfacc-r"), calls(f, apiAccount+".create", 2), calls(f, apiAccount+".set", 0),
				),
			},
		},
	})
}

func TestFileServiceRsyncAccountDelete(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		inject func(f *dsmfake.Fake)
		want   string
		left   []string
	}{
		// DSM answers 6705 for an account already gone: done, once read.
		"already gone": {func(f *dsmfake.Fake) { f.FailAfterOnce(apiAccount+".delete", 6705) }, "", nil},
		// A refusal is read once and reported; the final destroy then deletes it.
		"refused": {func(f *dsmfake.Fake) { f.FailOnce(apiAccount+".delete", 105) }, `Deleting DSM rsync account`, nil},
		// A lost reply is read until the account is gone.
		"lost reply": {func(f *dsmfake.Fake) { f.FailAfterOnce(apiAccount+".delete", 100) }, "", nil},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			withUser(f, "tfacc-r", 1030)

			step := resource.TestStep{
				PreConfig: func() { tc.inject(f) },
				Config:    removedAccount(f, true),
			}
			if tc.want != "" {
				step.ExpectError = regexp.MustCompile(tc.want)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: accountConfig(f, "tfacc-r", 1)}, step},
			})

			if got := f.RsyncAccounts(); strings.Join(got, ",") != strings.Join(tc.left, ",") {
				t.Errorf("rsync accounts %v, want %v", got, tc.left)
			}

			// A refused delete is retried only by the test's final destroy.
			want := 1
			if tc.want != "" {
				want = 2
			}

			if n := f.Calls(apiAccount + ".delete"); n != want {
				t.Errorf("%d delete calls, want %d", n, want)
			}
		})
	}
}

// Several rsync accounts created, changed and destroyed in one run all take
// the account lock in turn: the fake holds each write open and fails the
// test when another one arrives meanwhile.
func TestFileServiceRsyncAccountsInParallel(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.HoldRsyncAccountWrites(50 * time.Millisecond)
	names := []string{"tfacc-r1", "tfacc-r2", "tfacc-r3", "tfacc-r4"}

	for i, n := range names {
		withUser(f, n, 1100+i)
	}

	cfg := func(version int) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_fileservice_rsync_account" "test" {
  count               = 4
  user                = "tfacc-r${count.index + 1}"
  password_wo         = "pw-%d"
  password_wo_version = %d
}
`, version, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             accounts(f),
		Steps: []resource.TestStep{
			{Config: cfg(1), Check: accounts(f, names...)},
			{Config: cfg(2), Check: calls(f, apiAccount+".set", len(names))},
		},
	})
}

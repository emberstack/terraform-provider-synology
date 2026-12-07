package fileservice_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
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

func TestRsyncAccountLifecycle(t *testing.T) {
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

func TestRsyncAccountRefusals(t *testing.T) {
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

// A create whose reply is lost reads DSM once: the account it finds is saved
// tainted, with an error, and the create is not sent again.
func TestRsyncAccountLostReply(t *testing.T) {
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

// A password write DSM did not acknowledge keeps the prior version, so the
// next apply sends it again.
func TestRsyncAccountPasswordNotAcknowledged(t *testing.T) {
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
func TestRsyncAccountReplacedUser(t *testing.T) {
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
				Config: acctest.FakeConfig(f, "removed {\n  from = "+accountAddress+"\n  lifecycle {\n    destroy = false\n  }\n}\n"),
			},
		},
	})

	if got := f.RsyncAccounts(); !slices.Equal(got, []string{"tfacc-r"}) {
		t.Errorf("rsync accounts %v; the replaced user's account must stay", got)
	}
}

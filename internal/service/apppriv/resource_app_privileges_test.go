package apppriv_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func privFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Users = append(f.Users,
		map[string]any{"name": "tfacc-u", "uid": 1100, "description": "", "email": "", "expired": "normal"},
		map[string]any{"name": "tfacc-v", "uid": 1101, "description": "", "email": "", "expired": "normal"})
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-g", "gid": 65600, "description": ""})

	return f
}

func privConfig(f *dsmfake.Fake, app, body string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_app_privileges" "test" {
  app_id = %q
%s
}
`, app, body))
}

func dsmRule(f *dsmfake.Fake, app, typ, name, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.AppRule(app, typ, name); got != want {
			return fmt.Errorf("DSM rule of %s %s on %s = %q, want %q", typ, name, app, got, want)
		}

		return nil
	}
}

func TestAppPrivilegesLifecycle(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves the rules in DSM.
		CheckDestroy: dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=192.0.2.0/255.255.255.0;deny=198.51.100.7"),
		Steps: []resource.TestStep{
			{
				Config: privConfig(f, "SYNO.FTP", `
  users  = { "tfacc-u" = { access = "allow" } }
  groups = { "tfacc-g" = { access = "deny" } }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_app_privileges.test", "id", "SYNO.FTP"),
					resource.TestCheckResourceAttr("synology_app_privileges.test", "users.tfacc-u.access", "allow"),
					resource.TestCheckNoResourceAttr("synology_app_privileges.test", "users.tfacc-u.allow_ips"),
					dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=0.0.0.0;deny="),
					dsmRule(f, "SYNO.FTP", "group", "tfacc-g", "allow=;deny=0.0.0.0"),
					// The default rule is never touched.
					dsmRule(f, "SYNO.FTP", "everyone", "everyone", "allow=0.0.0.0;deny="),
				),
			},
			{
				// A custom rule; the group's rule is removed.
				Config: privConfig(f, "SYNO.FTP", `
  users = {
    "tfacc-u" = {
      access    = "custom"
      allow_ips = ["192.0.2.0/255.255.255.0"]
      deny_ips  = ["198.51.100.7"]
    }
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_app_privileges.test", "groups.%", "0"),
					resource.TestCheckResourceAttr("synology_app_privileges.test", "users.tfacc-u.access", "custom"),
					dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=192.0.2.0/255.255.255.0;deny=198.51.100.7"),
					dsmRule(f, "SYNO.FTP", "group", "tfacc-g", ""),
				),
			},
			{
				ResourceName:      "synology_app_privileges.test",
				ImportState:       true,
				ImportStateId:     "SYNO.FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_app_privileges.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// A rule added in DSM shows as drift and is removed.
				PreConfig: func() { f.SetAppRule("SYNO.FTP", "user", "tfacc-v", []string{"0.0.0.0"}, nil) },
				Config: privConfig(f, "SYNO.FTP", `
  users = {
    "tfacc-u" = {
      access    = "custom"
      allow_ips = ["192.0.2.0/255.255.255.0"]
      deny_ips  = ["198.51.100.7"]
    }
  }
`),
				Check: dsmRule(f, "SYNO.FTP", "user", "tfacc-v", ""),
			},
		},
	})
}

// DSM itself takes rules like any other application.
func TestAppPrivilegesDesktop(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: privConfig(f, "SYNO.Desktop", `  users = { "tfacc-u" = { access = "allow" } }`),
				Check:  dsmRule(f, "SYNO.Desktop", "user", "tfacc-u", "allow=0.0.0.0;deny="),
			},
			{
				Config: privConfig(f, "SYNO.Desktop", `  groups = { "tfacc-g" = { access = "deny" } }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRule(f, "SYNO.Desktop", "user", "tfacc-u", ""),
					dsmRule(f, "SYNO.Desktop", "group", "tfacc-g", "allow=;deny=0.0.0.0"),
				),
			},
		},
	})
}

func TestAppPrivilegesCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := privFake(t)
	f.SetAppRule("SYNO.FTP", "user", "tfacc-v", []string{"0.0.0.0"}, nil)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow" } }`),
				ExpectError: regexp.MustCompile(`(?s)already has rules.*user "tfacc-v".*import`),
			},
			{
				// Listing the existing rule as it is takes it over.
				Config: privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow" }, "tfacc-v" = { access = "allow" } }`),
				Check:  dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=0.0.0.0;deny="),
			},
		},
	})
}

func TestAppPrivilegesRefusals(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	cases := []struct {
		config string
		want   string
	}{
		{privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "maybe" } }`), `Invalid access`},
		{privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow", allow_ips = ["192.0.2.1"] } }`), `Addresses without custom access`},
		{privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "custom" } }`), `Custom access without addresses`},
		{privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "custom", allow_ips = ["0.0.0.0"] } }`), `Custom access that is allow`},
		{privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.0/255.0.255.0"] } }`), `Invalid address`},
		{privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.1"], deny_ips = [] } }`), `Empty address list`},
		{privConfig(f, "SYNO.FTP", `  users = { "tfacc-nobody" = { access = "allow" } }`), `No such user`},
		{privConfig(f, "SYNO.FTP", `  groups = { "tfacc-nobody" = { access = "allow" } }`), `No such group`},
		{privConfig(f, "SYNO.Test.DomainOnly", `  users = { "tfacc-u" = { access = "allow" } }`), `Application not for local accounts`},
		{privConfig(f, "SYNO.Test.NoIP", `  users = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.1"] } }`), `Custom access is not offered`},
	}

	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{Config: tc.config, ExpectError: regexp.MustCompile(tc.want)})
	}

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})

	if f.Calls("SYNO.Core.AppPriv.Rule.set") != 0 || f.Calls("SYNO.Core.AppPriv.Rule.delete") != 0 {
		t.Fatal("a rule write was sent for a refused configuration")
	}
}

// DSM keeps the rules of an application it does not list, and an IPv4 network
// with a prefix length.
func TestAppPrivilegesUnlistedApplication(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: privConfig(f, "SYNO.Bogus", `  users = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.0/24"] } }`),
		}},
	})

	if n := f.Calls("SYNO.Core.AppPriv.Rule.set"); n != 1 {
		t.Errorf("%d set calls, want 1", n)
	}
}

// A rule failing to write leaves state with what DSM shows.
func TestAppPrivilegesFailedWrite(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "deny" } }`)},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.AppPriv.Rule.set", 3400) },
				Config:      privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow" } }`),
				ExpectError: regexp.MustCompile(`3400`),
			},
			{
				Config:             privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow" } }`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// A change made in DSM between the plan and the apply stops the apply.
func TestAppPrivilegesChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "deny" } }`)},
			{
				PreConfig:   func() { f.SetAppRuleOnRead(2, "SYNO.FTP", "user", "tfacc-v", []string{"0.0.0.0"}, nil) },
				Config:      privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow" } }`),
				ExpectError: regexp.MustCompile(`Application privileges changed after the plan`),
			},
			{
				Config: privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow" } }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=0.0.0.0;deny="),
					dsmRule(f, "SYNO.FTP", "user", "tfacc-v", ""),
				),
			},
		},
	})
}

// A set whose reply is lost is read back, never sent again.
func TestAppPrivilegesLostReply(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.FailAfterOnce("SYNO.Core.AppPriv.Rule.set", 100) },
			Config:    privConfig(f, "SYNO.FTP", `  groups = { "tfacc-g" = { access = "deny" } }`),
			Check: resource.ComposeAggregateTestCheckFunc(
				dsmRule(f, "SYNO.FTP", "group", "tfacc-g", "allow=;deny=0.0.0.0"),
				func(*terraform.State) error {
					if got := f.Calls("SYNO.Core.AppPriv.Rule.set"); got != 1 {
						return fmt.Errorf("%d set calls, want 1", got)
					}
					return nil
				},
			),
		}},
	})
}

// A change of several calls whose first reply is lost goes on once DSM shows
// that call's rules: every call is sent, and each only once.
func TestAppPrivilegesLostReplyBetweenSteps(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			// The deny is one set and the allow a second.
			PreConfig: func() { f.LoseReplyOnce("SYNO.Core.AppPriv.Rule.set") },
			Config: privConfig(f, "SYNO.FTP", `
  users  = { "tfacc-u" = { access = "allow" } }
  groups = { "tfacc-g" = { access = "deny" } }
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				dsmRule(f, "SYNO.FTP", "group", "tfacc-g", "allow=;deny=0.0.0.0"),
				dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=0.0.0.0;deny="),
			),
		}},
	})

	if got := f.Calls("SYNO.Core.AppPriv.Rule.set"); got != 2 {
		t.Fatalf("%d set calls, want 2", got)
	}
}

// A call DSM refuses ends the change: the calls after it are not sent, and
// state takes what DSM shows.
func TestAppPrivilegesFailedStepStopsTheRest(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "allow" } }`)},
			{
				PreConfig: func() { f.FailOnce("SYNO.Core.AppPriv.Rule.set", 3400) },
				// A set of the deny, then a delete of the user's rule.
				Config:      privConfig(f, "SYNO.FTP", `  groups = { "tfacc-g" = { access = "deny" } }`),
				ExpectError: regexp.MustCompile(`3400`),
			},
		},
	})

	if got := f.Calls("SYNO.Core.AppPriv.Rule.delete"); got != 0 {
		t.Fatalf("%d delete calls after the refused set, want 0", got)
	}

	if got := f.AppRule("SYNO.FTP", "user", "tfacc-u"); got != "allow=0.0.0.0;deny=" {
		t.Fatalf("the user's rule is %q, want the one it had", got)
	}
}

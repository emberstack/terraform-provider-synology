package apppriv_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// everyone is the type and the name of an application's everyone rule.
const everyone = "everyone"

// A configuration without everyone never writes the rule and plans nothing for
// it, whatever DSM has; state shows it.
func TestAppPrivilegesEveryoneUnset(t *testing.T) {
	t.Parallel()

	f := privFake(t)
	body := `  users = { "tfacc-u" = { access = "allow" } }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: privConfig(f, "SYNO.FTP", body),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(privAddress, "everyone.access", "allow"),
					resource.TestCheckNoResourceAttr(privAddress, "everyone.allow_ips"),
					dsmRule(f, "SYNO.FTP", everyone, everyone, "allow=0.0.0.0;deny="),
				),
			},
			{
				PreConfig: func() { f.SetAppRule("SYNO.FTP", everyone, everyone, nil, []string{"0.0.0.0"}) },
				Config:    privConfig(f, "SYNO.FTP", body),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(privAddress, "everyone.access", "deny"),
					dsmRule(f, "SYNO.FTP", everyone, everyone, "allow=;deny=0.0.0.0"),
				),
			},
			{
				// A change made after the plan stops nothing and stays.
				Config: privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "deny" } }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.SetAppRule("SYNO.FTP", everyone, everyone, []string{"192.0.2.1"}, nil) }),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=;deny=0.0.0.0"),
					dsmRule(f, "SYNO.FTP", everyone, everyone, "allow=192.0.2.1;deny="),
				),
			},
		},
	})

	if got := f.Calls("SYNO.Core.AppPriv.Rule.set"); got != 2 {
		t.Errorf("%d set calls, want the user's 2", got)
	}
}

func TestAppPrivilegesEveryoneLifecycle(t *testing.T) {
	t.Parallel()

	f := privFake(t)
	custom := `
  everyone = {
    access    = "custom"
    allow_ips = ["192.0.2.0/255.255.255.0"]
    deny_ips  = ["198.51.100.7"]
  }
`
	stored := "allow=192.0.2.0/255.255.255.0;deny=198.51.100.7"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves the rule in DSM.
		CheckDestroy: dsmRule(f, "SYNO.FTP", everyone, everyone, stored),
		Steps: []resource.TestStep{
			{
				// Creating replaces the rule DSM starts with.
				Config: privConfig(f, "SYNO.FTP", `
  users    = { "tfacc-u" = { access = "allow" } }
  everyone = { access = "deny" }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(privAddress, "everyone.access", "deny"),
					dsmRule(f, "SYNO.FTP", everyone, everyone, "allow=;deny=0.0.0.0"),
					dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=0.0.0.0;deny="),
					dsmRule(f, "SYNO.Desktop", everyone, everyone, "allow=0.0.0.0;deny="),
				),
			},
			{
				Config: privConfig(f, "SYNO.FTP", custom),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(privAddress, "everyone.allow_ips.#", "1"),
					resource.TestCheckResourceAttr(privAddress, "everyone.deny_ips.#", "1"),
					dsmRule(f, "SYNO.FTP", everyone, everyone, stored),
					dsmRule(f, "SYNO.FTP", "user", "tfacc-u", ""),
				),
			},
			{
				ResourceName:      privAddress,
				ImportState:       true,
				ImportStateId:     "SYNO.FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    privAddress,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// A change made in DSM shows as drift and is put back.
				PreConfig: func() { f.SetAppRule("SYNO.FTP", everyone, everyone, []string{"0.0.0.0"}, nil) },
				Config:    privConfig(f, "SYNO.FTP", custom),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(privAddress, plancheck.ResourceActionUpdate),
				}},
				Check: dsmRule(f, "SYNO.FTP", everyone, everyone, stored),
			},
			{
				// Taken out of the configuration, the rule stays.
				Config: privConfig(f, "SYNO.FTP", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: dsmRule(f, "SYNO.FTP", everyone, everyone, stored),
			},
		},
	})
}

// An application DSM does not list has no everyone rule until one is written.
func TestAppPrivilegesEveryoneAbsent(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: privConfig(f, "SYNO.Bogus", ""),
				Check:  resource.TestCheckNoResourceAttr(privAddress, "everyone.access"),
			},
			{
				Config: privConfig(f, "SYNO.Bogus", `  everyone = { access = "allow" }`),
				Check:  dsmRule(f, "SYNO.Bogus", everyone, everyone, "allow=0.0.0.0;deny="),
			},
		},
	})
}

// A managed everyone rule changed between the plan and the apply stops the
// apply, like a user's rule.
func TestAppPrivilegesEveryoneChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: privConfig(f, "SYNO.FTP", `  everyone = { access = "deny" }`)},
			{
				Config: privConfig(f, "SYNO.FTP", `  everyone = { access = "allow" }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.SetAppRule("SYNO.FTP", everyone, everyone, []string{"192.0.2.1"}, nil) }),
				}},
				ExpectError: regexp.MustCompile(`Application privileges changed after the plan`),
			},
		},
	})

	if got := f.AppRule("SYNO.FTP", everyone, everyone); got != "allow=192.0.2.1;deny=" {
		t.Fatalf("the everyone rule is %q, want the one it was given", got)
	}
}

// A set of the everyone rule whose reply is lost is read back, never sent
// again.
func TestAppPrivilegesEveryoneLostReply(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.LoseReplyOnce("SYNO.Core.AppPriv.Rule.set") },
			Config:    privConfig(f, "SYNO.FTP", `  everyone = { access = "deny" }`),
			Check:     dsmRule(f, "SYNO.FTP", everyone, everyone, "allow=;deny=0.0.0.0"),
		}},
	})

	if got := f.Calls("SYNO.Core.AppPriv.Rule.set"); got != 1 {
		t.Fatalf("%d set calls, want 1", got)
	}
}

// The everyone rule is checked like a user's.
func TestAppPrivilegesEveryoneRefusals(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	cases := []struct {
		config string
		want   string
	}{
		{privConfig(f, "SYNO.FTP", `  everyone = { access = "maybe" }`), `Invalid access`},
		{privConfig(f, "SYNO.FTP", `  everyone = { access = "custom" }`), `Custom access without addresses`},
		{privConfig(f, "SYNO.FTP", `  everyone = { access = "deny", deny_ips = ["192.0.2.1"] }`), `Addresses without custom access`},
		{privConfig(f, "SYNO.Test.NoIP", `  everyone = { access = "custom", deny_ips = ["192.0.2.1"] }`), `Custom access is not offered`},
	}

	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{Config: tc.config, ExpectError: regexp.MustCompile(tc.want)})
	}

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})

	if got := f.Calls("SYNO.Core.AppPriv.Rule.set"); got != 0 {
		t.Fatalf("%d set calls for refused configurations, want 0", got)
	}
}

// The acceptance tests' write guard refuses the everyone rule unless the
// allow-list names the application, and lets a configuration without the rule
// through.
func TestAppPrivilegesEveryoneWriteGuard(t *testing.T) {
	t.Parallel()

	f := privFake(t)
	users := `  users = { "tfacc-u" = { access = "allow" } }`
	denied := users + "\n" + `  everyone = { access = "deny" }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, "tfacc-")),
		Steps: []resource.TestStep{
			{Config: privConfig(f, "SYNO.FTP", users)},
			{
				Config:      privConfig(f, "SYNO.FTP", denied),
				ExpectError: regexp.MustCompile(`write\s+guard`),
			},
		},
	})

	if got := f.AppRule("SYNO.FTP", everyone, everyone); got != "allow=0.0.0.0;deny=" {
		t.Fatalf("the everyone rule is %q after a refused write, want the one it had", got)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f,
			provider.EnvAccWritePrefix, "tfacc-",
			provider.EnvAccWriteAllow, dsmapppriv.AllowClass+"=SYNO.FTP",
		)),
		Steps: []resource.TestStep{{
			Config: privConfig(f, "SYNO.FTP", denied),
			Check:  dsmRule(f, "SYNO.FTP", everyone, everyone, "allow=;deny=0.0.0.0"),
		}},
	})
}

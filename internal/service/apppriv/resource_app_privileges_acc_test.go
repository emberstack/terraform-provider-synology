package apppriv_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// The tests write rules for FTP, whose service is off on the test DSM and
// whose only rule there is the default. Only TestAccAppPrivilegesEveryone writes
// that one, when the operator allows it.

func accPrivConfig(prefix, password, rules string) string {
	return fmt.Sprintf(`
provider "synology" {}

resource "synology_user" "u" {
  name                = "%[1]s-u"
  password_wo         = %[2]q
  password_wo_version = 1
  deletion_protection = false
}

resource "synology_group" "g" {
  name                = "%[1]s-g"
  deletion_protection = false
}

resource "synology_app_privileges" "ftp" {
  app_id = "SYNO.FTP"
%[3]s
}
`, prefix, password, rules)
}

// dsmRulesLive checks FTP's rules for the test's principals, and that the
// default rule is still there.
func dsmRulesLive(c *client.Client, prefix string, want map[string]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		rules, err := dsmapppriv.Rules(context.Background(), c, "SYNO.FTP")
		if err != nil {
			return err
		}

		got := map[string]string{}
		everyone := false

		for _, r := range rules {
			if r.Type == dsmapppriv.TypeEveryone {
				everyone = slices.Equal(r.AllowIP, []string{dsmapppriv.AnyAddress})
			}

			if strings.HasPrefix(r.Name, prefix) {
				got[r.Type+":"+r.Name] = "allow=" + strings.Join(r.AllowIP, ",") + ";deny=" + strings.Join(r.DenyIP, ",")
			}
		}

		if !everyone {
			return fmt.Errorf("the default rule of SYNO.FTP changed")
		}

		if fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM rules = %v, want %v", got, want)
		}

		return nil
	}
}

// TestAccAppPrivileges allows a tfacc- user and denies a tfacc- group on
// FTP, gives the user address rules, imports, and leaves the rules on
// destroy; the sweeps delete the principals, and DSM drops their rules.
func TestAccAppPrivileges(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users, acctest.Groups)
	prefix := acctest.Prefix + token
	user, group := prefix+"-u", prefix+"-g"

	password := acctest.Password(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accPrivConfig(prefix, password, `
  users  = { (synology_user.u.name) = { access = "allow" } }
  groups = { (synology_group.g.name) = { access = "deny" } }
`),
				Check: dsmRulesLive(c, prefix, map[string]string{
					"user:" + user:   "allow=0.0.0.0;deny=",
					"group:" + group: "allow=;deny=0.0.0.0",
				}),
			},
			{
				Config: accPrivConfig(prefix, password, `
  users = {
    (synology_user.u.name) = {
      access    = "custom"
      allow_ips = ["192.0.2.0/255.255.255.0"]
      deny_ips  = ["198.51.100.7"]
    }
  }
`),
				Check: dsmRulesLive(c, prefix, map[string]string{
					"user:" + user: "allow=192.0.2.0/255.255.255.0;deny=198.51.100.7",
				}),
			},
			{
				ResourceName:      "synology_app_privileges.ftp",
				ImportState:       true,
				ImportStateId:     "SYNO.FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_app_privileges.ftp",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// An empty policy removes the rules.
				Config: accPrivConfig(prefix, password, ""),
				Check:  dsmRulesLive(c, prefix, map[string]string{}),
			},
		},
	})
}

// everyoneRuleLive returns the addresses FTP's everyone rule allows and denies.
func everyoneRuleLive(ctx context.Context, c *client.Client) ([2][]string, error) {
	rules, err := dsmapppriv.Rules(ctx, c, "SYNO.FTP")
	if err != nil {
		return [2][]string{}, err
	}

	i := slices.IndexFunc(rules, func(r dsmapppriv.Rule) bool { return r.Type == dsmapppriv.TypeEveryone })
	if i < 0 {
		return [2][]string{}, fmt.Errorf("SYNO.FTP has no everyone rule")
	}

	return [2][]string{rules[i].AllowIP, rules[i].DenyIP}, nil
}

// TestAccAppPrivilegesEveryone changes FTP's default privilege through every
// kind of access and puts back the rule DSM had. It writes a rule no tfacc-
// name marks, so it runs only when SYNOLOGY_ACC_WRITE_ALLOW holds
// everyone_app=SYNO.FTP.
func TestAccAppPrivilegesEveryone(t *testing.T) {
	c, _ := acctest.Setup(t)

	cfg, err := provider.ClientConfigFromEnv(os.LookupEnv, "acctest")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(cfg.WriteAllow[dsmapppriv.AllowClass], "SYNO.FTP") {
		t.Skipf("%s does not list %s=SYNO.FTP; writing the default privilege is opt-in", provider.EnvAccWriteAllow, dsmapppriv.AllowClass)
	}

	acctest.SettingsSnapshot(t, func(ctx context.Context) ([2][]string, error) {
		return everyoneRuleLive(ctx, c)
	}, func(ctx context.Context, before [2][]string) error {
		return dsmapppriv.SetEveryone(ctx, c, "SYNO.FTP", before[0], before[1])
	})

	const address = "synology_app_privileges.ftp"

	config := func(everyone string) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_app_privileges" "ftp" {
  app_id = "SYNO.FTP"
%s
}
`, everyone))
	}

	shows := func(allow, deny string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			rule, err := everyoneRuleLive(context.Background(), c)
			if err != nil {
				return err
			}

			if a, d := strings.Join(rule[0], ","), strings.Join(rule[1], ","); a != allow || d != deny {
				return fmt.Errorf("DSM's everyone rule allows %q and denies %q, want %q and %q", a, d, allow, deny)
			}

			return nil
		}
	}

	before, err := everyoneRuleLive(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}

	unchanged := shows(strings.Join(before[0], ","), strings.Join(before[1], ","))

	custom := `
  everyone = {
    access    = "custom"
    allow_ips = ["192.0.2.0/255.255.255.0"]
    deny_ips  = ["198.51.100.7"]
  }`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		// Destroy leaves the rule as it is.
		CheckDestroy: shows("0.0.0.0", ""),
		Steps: []resource.TestStep{
			{
				// Unset, the rule is shown and left alone.
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(address, "everyone.access"),
					unchanged,
				),
			},
			{
				Config: config(`  everyone = { access = "deny" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "everyone.access", "deny"),
					shows("", "0.0.0.0"),
				),
			},
			{
				Config: config(custom),
				Check:  shows("192.0.2.0/255.255.255.0", "198.51.100.7"),
			},
			{
				ResourceName:      address,
				ImportState:       true,
				ImportStateId:     "SYNO.FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Taken out of the configuration, the rule stays.
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: shows("192.0.2.0/255.255.255.0", "198.51.100.7"),
			},
			{
				Config: config(`  everyone = { access = "allow" }`),
				Check:  shows("0.0.0.0", ""),
			},
		},
	})
}

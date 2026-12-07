package appportal_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accRuleConfig is a tfacc- profile and a rule on port 443 of a host nobody
// resolves, sharing DSM's existing listener; extra goes inside the rule.
func accRuleConfig(token, extra string) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_appportal_access_control_profile" "test" {
  name = "tfacc-%[1]s"
  rules = [
    { address = "192.0.2.0/24", allow = true },
    { allow = false },
  ]
}

resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-%[1]s"
  source      = { protocol = "https", hostname = "tfacc-%[1]s.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
%[2]s}
`, token, extra))
}

func TestAccAppPortalReverseProxy(t *testing.T) {
	_, token := acctest.Setup(t, acctest.ReverseProxyRules, acctest.AccessControlProfiles)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accRuleConfig(token, `
  hsts                      = true
  access_control_profile_id = synology_appportal_access_control_profile.test.id
  custom_headers = [
    { name = "Upgrade", value = "$http_upgrade" },
    { name = "Connection", value = "$connection_upgrade" },
  ]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(ruleAddr, "id"),
					resource.TestCheckResourceAttr(ruleAddr, "hsts", "true"),
					resource.TestCheckResourceAttr(ruleAddr, "custom_headers.#", "2"),
					resource.TestCheckResourceAttrPair(ruleAddr, "access_control_profile_id", profileAddr, "id"),
					resource.TestCheckResourceAttr(profileAddr, "rules.#", "2"),
				),
			},
			{
				Config: accRuleConfig(token, `
  connect_timeout             = 30
  read_timeout                = 600
  http_version                = "1.0"
  use_destination_error_pages = false
  custom_headers              = [{ name = "X-Forwarded-Host", value = "$host" }]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ruleAddr, "hsts", "false"),
					resource.TestCheckNoResourceAttr(ruleAddr, "access_control_profile_id"),
					resource.TestCheckResourceAttr(ruleAddr, "read_timeout", "600"),
					resource.TestCheckResourceAttr(ruleAddr, "http_version", "1.0"),
				),
			},
			{
				ResourceName:      ruleAddr,
				ImportState:       true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) { return s.RootModule().Resources[ruleAddr].Primary.ID, nil },
				ImportStateVerify: true,
			},
			{
				ResourceName:    ruleAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:      profileAddr,
				ImportState:       true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) { return s.RootModule().Resources[profileAddr].Primary.ID, nil },
				ImportStateVerify: true,
			},
			{
				// A second rule on DSM's own HTTPS port is refused at plan time.
				Config: accRuleConfig(token, "") + fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "dsm" {
  description = "tfacc-%[1]s-dsm"
  source      = { protocol = "https", hostname = "tfacc-%[1]s.example.com", port = 5001 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`, token),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(spaced("is one DSM serves its own web interface")),
			},
			{
				// A second rule with the same source is refused by the
				// provider before DSM sees it: DSM's own refusal (4154)
				// reads "appeared in DSM while this one was being created".
				Config: accRuleConfig(token, "") + fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "copy" {
  description = "tfacc-%[1]s-copy"
  source      = { protocol = "https", hostname = "tfacc-%[1]s.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
}
`, token),
				ExpectError: regexp.MustCompile("(?s)" + spaced("Source is taken") + ".*" + spaced("already answers")),
			},
			{Config: accRuleConfig(token, "")},
		},
	})
}

func TestAccAppPortalDataSources(t *testing.T) {
	acctest.PreCheck(t)

	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_appportal_reverse_proxies" "all" {}
data "synology_appportal_access_control_profiles" "all" {}
data "synology_appportal_applications" "all" {}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_appportal_reverse_proxies.all", "rules.#"),
				resource.TestCheckResourceAttrSet("data.synology_appportal_access_control_profiles.all", "profiles.#"),
				resource.TestCheckResourceAttrSet("data.synology_appportal_applications.all", "applications.0.id"),
			),
		}},
	})
}

func TestAccAppPortalApplication(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t)
	acctest.SkipUnlessAliasRestorable(t, c)

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (string, error) {
			a, err := dsmappportal.GetApplication(ctx, c, fileStation)
			return dsmStr(a.Alias), err
		},
		func(ctx context.Context, alias string) error {
			a, err := dsmappportal.GetApplication(ctx, c, fileStation)
			if err != nil {
				return err
			}

			var p *string
			if alias != "" {
				p = &alias
			}

			return dsmappportal.SetAlias(ctx, c, a, p)
		})

	alias := "tfacc-" + token

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_appportal_application\" \"test\" {\n  application_id = %q\n  alias = %q\n}\n", fileStation, alias)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appAddr, "alias", alias),
					resource.TestCheckResourceAttr(appAddr, "display_name", "File Station"),
					resource.TestCheckResourceAttrSet(appAddr, "default_alias"),
				),
			},
			{ResourceName: appAddr, ImportState: true, ImportStateId: fileStation, ImportStateVerify: true},
			{ResourceName: appAddr, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_appportal_application\" \"test\" {\n  application_id = %q\n  alias = \"\"\n}\n", fileStation)),
				Check:  resource.TestCheckResourceAttr(appAddr, "alias", ""),
			},
		},
	})
}

func TestAccAppPortalOptions(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	before, err := dsmappportal.GetOptions(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (bool, error) {
			o, err := dsmappportal.GetOptions(ctx, c)
			if err != nil {
				return false, err
			}

			return *o.ShowTitleBar, nil
		},
		func(ctx context.Context, show bool) error { return dsmappportal.SetOptions(ctx, c, show) })

	flipped := !*before.ShowTitleBar

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_appportal_options\" \"test\" {\n  show_title_bar = %v\n}\n", flipped)),
				Check:  resource.TestCheckResourceAttr(optionsAddr, "show_title_bar", fmt.Sprint(flipped)),
			},
			{ResourceName: optionsAddr, ImportState: true, ImportStateId: "appportal_options", ImportStateVerify: true},
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_appportal_options\" \"test\" {\n  show_title_bar = %v\n}\n", !flipped)),
				Check:  resource.TestCheckResourceAttr(optionsAddr, "show_title_bar", fmt.Sprint(!flipped)),
			},
		},
	})
}

func dsmStr(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

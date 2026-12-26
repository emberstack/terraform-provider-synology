package appportal_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	appAddr      = "synology_appportal_application.test"
	optionsAddr  = "synology_appportal_options.test"
	fileStation  = "SYNO.SDS.App.FileStation3.Instance"
	audioStation = "SYNO.SDS.AudioStation.Application"
)

func appConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_application" "test" {
  application_id = %q
%s}
`, fileStation, body))
}

func aliasIs(f *dsmfake.Fake, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.AppAlias(fileStation); got != want {
			return fmt.Errorf("DSM alias = %q, want %q", got, want)
		}

		return nil
	}
}

func TestApplicationLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves the alias as it is.
		CheckDestroy: aliasIs(f, ""),
		Steps: []resource.TestStep{
			{
				Config: appConfig(f, "  alias = \"tfacc-files\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appAddr, "id", fileStation),
					resource.TestCheckResourceAttr(appAddr, "alias", "tfacc-files"),
					resource.TestCheckResourceAttr(appAddr, "display_name", "File Station"),
					resource.TestCheckResourceAttr(appAddr, "default_alias", "file"),
					resource.TestCheckResourceAttr(appAddr, "default_https_port", "7001"),
					aliasIs(f, "tfacc-files"),
				),
			},
			{
				// Unset: not managed; a change in DSM shows and plans nothing.
				PreConfig: func() { f.SetAppAlias(fileStation, "tfacc-other") },
				Config:    appConfig(f, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(appAddr, "alias", "tfacc-other"),
			},
			{
				ResourceName:      appAddr,
				ImportState:       true,
				ImportStateId:     fileStation,
				ImportStateVerify: true,
			},
			{
				ResourceName:    appAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// "" removes the alias, and nothing else is shown as changing.
				Config: appConfig(f, "  alias = \"\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(appAddr, tfjsonpath.New("default_http_port"), knownvalue.Int64Exact(7000)),
						plancheck.ExpectKnownValue(appAddr, tfjsonpath.New("default_https_port"), knownvalue.Int64Exact(7001)),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(appAddr, "alias", ""), aliasIs(f, "")),
			},
		},
	})

	if n := f.Calls("SYNO.Core.AppPortal.set"); n != 2 {
		t.Errorf("%d set calls, want 2", n)
	}
}

// DSM may suggest no port for an application, and suggest one later. A plan made
// before it does, for a change of the alias, must not promise that there is
// none: the apply that finds one would then fail.
func TestApplicationDefaultPortsAppear(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetAppDefaultPorts(fileStation, 0, 0)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{
				Config: appConfig(f, "  alias = \"tfacc-files\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(appAddr, "default_http_port"),
					resource.TestCheckNoResourceAttr(appAddr, "default_https_port"),
				),
			},
			{
				PreConfig: func() { f.SetAppDefaultPorts(fileStation, 7000, 7001) },
				Config:    appConfig(f, "  alias = \"tfacc-files-2\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(appAddr, tfjsonpath.New("default_http_port")),
						plancheck.ExpectUnknownValue(appAddr, tfjsonpath.New("default_https_port")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appAddr, "alias", "tfacc-files-2"),
					resource.TestCheckResourceAttr(appAddr, "default_http_port", "7000"),
					resource.TestCheckResourceAttr(appAddr, "default_https_port", "7001"),
				),
			},
		},
	})
}

func TestApplicationRefusals(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		config string
		want   string
	}{
		"invalid alias":       {fmt.Sprintf("resource \"synology_appportal_application\" \"test\" {\n  application_id = %q\n  alias = \"a/b\"\n}\n", fileStation), `An alias has letters`},
		"unknown application": {"resource \"synology_appportal_application\" \"test\" {\n  application_id = \"SYNO.SDS.Nothing\"\n  alias = \"tfacc-x\"\n}\n", `lists no application "SYNO.SDS.Nothing"`},
		"another application's alias": {fmt.Sprintf("resource \"synology_appportal_application\" \"test\" {\n  application_id = %q\n  alias = \"tfacc-taken\"\n}\n", fileStation),
			`Application "Audio Station" uses the alias "tfacc-taken"`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.SetApplication(audioStation, "Audio Station", "audio")
			f.SetAppAlias(audioStation, "tfacc-taken")

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: acctest.FakeConfig(f, tc.config), PlanOnly: true, ExpectError: regexp.MustCompile(spaced(tc.want))}},
			})
		})
	}
}

// An application whose package was removed leaves the state; the
// configuration that still names it is refused.
func TestApplicationRemovedFromDSM(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetApplication(audioStation, "Audio Station", "audio")

	config := acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_appportal_application\" \"test\" {\n  application_id = %q\n}\n", audioStation))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr(appAddr, "default_alias", "audio")},
			{
				PreConfig:    func() { f.RemoveApplication(audioStation) },
				RefreshState: true,
				Check: func(s *terraform.State) error {
					if s.RootModule().Resources[appAddr] != nil {
						return fmt.Errorf("the application is still in state")
					}

					return nil
				},
				// The plan the step makes after the refresh.
				ExpectError: regexp.MustCompile(spaced(fmt.Sprintf(`lists no application %q`, audioStation))),
			},
		},
	})
}

func TestApplicationAliasRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce("SYNO.Core.AppPortal.set", 4103)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      appConfig(f, "  alias = \"tfacc-files\"\n"),
			ExpectError: regexp.MustCompile(spaced(`the alias is not valid or is used`)),
		}},
	})
}

func TestOptionsLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(body string) string {
		return acctest.FakeConfig(f, "resource \"synology_appportal_options\" \"test\" {\n"+body+"}\n")
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if f.PortalTitleBar() {
				return fmt.Errorf("destroy changed DSM's options")
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config("  show_title_bar = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(optionsAddr, "id", "appportal_options"),
					resource.TestCheckResourceAttr(optionsAddr, "show_title_bar", "false"),
				),
			},
			{Config: config(""), PlanOnly: true},
			{ResourceName: optionsAddr, ImportState: true, ImportStateId: "appportal_options", ImportStateVerify: true},
			{ResourceName: optionsAddr, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{ResourceName: optionsAddr, ImportState: true, ImportStateId: "other", ExpectError: regexp.MustCompile(spaced(`the only import ID is "appportal_options"`))},
		},
	})

	if n := f.Calls("SYNO.Core.AppPortal.Config.set"); n != 1 {
		t.Errorf("%d set calls, want 1", n)
	}
}

func TestAppPortalDataSources(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetReverseProxyRule(otherRule("tfacc-b", "tfacc-b.example.com", 443))
	f.SetReverseProxyRule(otherRule("tfacc-a", "tfacc-a.example.com", 443))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: profileConfig(f, "tfacc-acl", `[{ address = "192.0.2.1", allow = true }]`) + `
data "synology_appportal_reverse_proxies" "all" {}
data "synology_appportal_applications" "all" {}
data "synology_appportal_access_control_profiles" "all" {
  depends_on = [synology_appportal_access_control_profile.test]
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_appportal_reverse_proxies.all", "rules.#", "2"),
				resource.TestCheckResourceAttr("data.synology_appportal_reverse_proxies.all", "rules.0.description", "tfacc-a"),
				resource.TestCheckResourceAttr("data.synology_appportal_reverse_proxies.all", "rules.0.source.protocol", "https"),
				resource.TestCheckResourceAttr("data.synology_appportal_reverse_proxies.all", "rules.0.http_version", "1.1"),
				resource.TestCheckResourceAttr("data.synology_appportal_access_control_profiles.all", "profiles.#", "1"),
				resource.TestCheckResourceAttr("data.synology_appportal_access_control_profiles.all", "profiles.0.rules.0.address", "192.0.2.1"),
				resource.TestCheckResourceAttr("data.synology_appportal_applications.all", "applications.0.id", fileStation),
				resource.TestCheckResourceAttr("data.synology_appportal_applications.all", "applications.0.alias", ""),
			),
		}},
	})
}

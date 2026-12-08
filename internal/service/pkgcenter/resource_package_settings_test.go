package pkgcenter_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const settingsRes = "synology_package_settings.test"

func settingsConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_package_settings\" \"test\" {\n"+body+"}\n")
}

func setting(f *dsmfake.Fake, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.PackageSetting(key); got != want {
			return fmt.Errorf("DSM %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func sentOnly(f *dsmfake.Fake, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.LastKeys("SYNO.Core.Package.Setting.set"); !slices.Equal(got, want) {
			return fmt.Errorf("the last set sent %v, want %v", got, want)
		}

		return nil
	}
}

func TestPackageSettingsLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	factories := acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, "tfacc-", provider.EnvAccWriteSettings, "1"))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		// Destroy leaves DSM as it is.
		CheckDestroy: setting(f, "enable_dsm", false),
		Steps: []resource.TestStep{
			{
				// Unset, a setting shows what DSM has and nothing is sent.
				Config: settingsConfig(f, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "id", "package_center"),
					resource.TestCheckResourceAttr(settingsRes, "notify_on_desktop", "true"),
					// enable_autoupdate decides, whatever autoupdateimportant says.
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "off"),
					calls(f, "SYNO.Core.Package.Setting.set", 0),
				),
			},
			{
				Config: settingsConfig(f, "  notify_on_desktop = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "notify_on_desktop", "false"),
					setting(f, "enable_dsm", false),
					sentOnly(f, "enable_dsm"),
					// What the provider does not manage stays.
					setting(f, "update_channel", true),
					setting(f, "enable_autoupdate", false),
					setting(f, "autoupdateimportant", true),
				),
			},
			{
				// Already as configured: nothing is sent.
				Config: settingsConfig(f, "  notify_on_desktop = false\n"),
				Check:  calls(f, "SYNO.Core.Package.Setting.set", 1),
			},
			{
				ResourceName:                         settingsRes,
				ImportState:                          true,
				ImportStateId:                        "package_center",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "id",
			},
			{
				ResourceName:    settingsRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  settingsRes,
				ImportState:   true,
				ImportStateId: "other",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}

func TestPackageSettingsIgnoredWrite(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IgnoreOnce("SYNO.Core.Package.Setting.set")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, "tfacc-", provider.EnvAccWriteSettings, "1")),
		Steps: []resource.TestStep{{
			Config:      settingsConfig(f, "  notify_on_desktop = false\n"),
			ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
		}},
	})
}

func TestPackageSettingsNeedTheSettingsOptIn(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, "tfacc-")),
		Steps: []resource.TestStep{{
			Config:      settingsConfig(f, "  notify_on_desktop = false\n"),
			ExpectError: regexp.MustCompile(`settings writes are not allowed`),
		}},
	})

	if got := f.Calls("SYNO.Core.Package.Setting.set"); got != 0 {
		t.Errorf("%d settings writes reached DSM", got)
	}
}

// policyKeys checks the three keys DSM keeps the automatic-update policy in.
func policyKeys(f *dsmfake.Fake, enable, all, important bool) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		setting(f, "enable_autoupdate", enable), setting(f, "autoupdateall", all), setting(f, "autoupdateimportant", important),
	)
}

func policyConfig(f *dsmfake.Fake, policy string) string {
	return settingsConfig(f, "  auto_update = \""+policy+"\"\n")
}

func TestPackageSettingsAutoUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	policySent := []string{"autoupdateall", "autoupdateimportant", "enable_autoupdate"}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, "tfacc-", provider.EnvAccWriteSettings, "1")),
		Steps: []resource.TestStep{
			{
				// DSM already has the policy: nothing is sent.
				Config: policyConfig(f, "off"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "off"),
					resource.TestCheckResourceAttr(settingsRes, "notify_on_desktop", "true"),
					calls(f, "SYNO.Core.Package.Setting.set", 0),
				),
			},
			{
				Config: policyConfig(f, "important"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "important"),
					policyKeys(f, true, false, true),
					sentOnly(f, policySent...),
					// What the provider does not manage stays.
					setting(f, "enable_dsm", true),
					setting(f, "update_channel", true),
					setting(f, "enable_email", false),
				),
			},
			{
				// Off keeps autoupdateimportant as it was, as DSM does.
				Config: policyConfig(f, "off"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "off"),
					policyKeys(f, false, false, true),
					sentOnly(f, policySent...),
				),
			},
			{
				Config: policyConfig(f, "all"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "all"),
					policyKeys(f, true, true, false),
					sentOnly(f, policySent...),
				),
			},
			{
				// Both settings go in one write.
				Config: settingsConfig(f, "  notify_on_desktop = false\n  auto_update = \"off\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "off"),
					resource.TestCheckResourceAttr(settingsRes, "notify_on_desktop", "false"),
					policyKeys(f, false, false, false),
					setting(f, "enable_dsm", false),
					sentOnly(f, append(policySent, "enable_dsm")...),
					calls(f, "SYNO.Core.Package.Setting.set", 4),
				),
			},
			{
				// A policy changed in DSM is put back.
				PreConfig: func() {
					f.SetPackageSetting("enable_autoupdate", true)
					f.SetPackageSetting("autoupdateall", true)
				},
				Config: settingsConfig(f, "  notify_on_desktop = false\n  auto_update = \"off\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					policyKeys(f, false, false, false),
					sentOnly(f, policySent...),
					calls(f, "SYNO.Core.Package.Setting.set", 5),
				),
			},
		},
	})
}

func TestPackageSettingsCustomAutoUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	// A policy chosen per package.
	f.SetPackageSetting("enable_autoupdate", true)
	f.SetPackageSetting("autoupdateimportant", false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, "tfacc-", provider.EnvAccWriteSettings, "1")),
		Steps: []resource.TestStep{
			{
				// Unset, it shows as custom and nothing is sent.
				Config: settingsConfig(f, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "custom"),
					calls(f, "SYNO.Core.Package.Setting.set", 0),
				),
			},
			{
				Config:      policyConfig(f, "custom"),
				ExpectError: regexp.MustCompile(`Invalid auto_update`),
			},
			{
				Config:      policyConfig(f, "latest"),
				ExpectError: regexp.MustCompile(`Invalid auto_update`),
			},
			{
				// Another policy replaces it.
				Config: policyConfig(f, "important"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settingsRes, "auto_update", "important"),
					policyKeys(f, true, false, true),
					calls(f, "SYNO.Core.Package.Setting.set", 1),
				),
			},
		},
	})
}

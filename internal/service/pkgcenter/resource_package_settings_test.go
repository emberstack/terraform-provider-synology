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

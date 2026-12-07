package security_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const autoBlockAPI = "SYNO.Core.Security.AutoBlock"

func TestAutoBlockLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dsmHas(f, autoBlockAPI, "enable", false),
		Steps: []resource.TestStep{
			{
				Config: config(f, "synology_security_autoblock", "  enabled = true\n  attempts = 50\n  expire_days = 3\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "id", "autoblock"),
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "enabled", "true"),
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "attempts", "50"),
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "within_minutes", "5"),
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "expire_days", "3"),
					dsmHas(f, autoBlockAPI, "expire_day", 3),
					sent(f, autoBlockAPI+".set", "[attempts enable enable_expire expire_day within_mins]"),
				),
			},
			{
				PreConfig: func() { f.SetSecuritySetting(autoBlockAPI, "within_mins", 7) },
				Config:    config(f, "synology_security_autoblock", "  enabled = true\n  attempts = 50\n  expire_days = 3\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr("synology_security_autoblock.test", "within_minutes", "7"),
			},
			{
				// Blocks that never expire: enable_expire false.
				Config: config(f, "synology_security_autoblock", "  attempts = 50\n  expire_days = 0\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "expire_days", "0"),
					dsmHas(f, autoBlockAPI, "expire_day", 0),
					sent(f, autoBlockAPI+".set", "[attempts enable enable_expire within_mins]"),
					calls(f, autoBlockAPI+".set", 2),
				),
			},
			{
				ResourceName:      "synology_security_autoblock.test",
				ImportState:       true,
				ImportStateId:     "autoblock",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_security_autoblock.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Off, DSM shows its defaults; the unset settings follow.
				Config: config(f, "synology_security_autoblock", "  enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "enabled", "false"),
					resource.TestCheckResourceAttr("synology_security_autoblock.test", "attempts", "10"),
					sent(f, autoBlockAPI+".set", "[attempts enable enable_expire within_mins]"),
				),
			},
		},
	})
}

func TestAutoBlockRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, "synology_security_autoblock", "  attempts = 0\n"), ExpectError: regexp.MustCompile(`attempts\s+must\s+be\s+1\s+to`)},
			{Config: config(f, "synology_security_autoblock", "  expire_days = 1000\n"), ExpectError: regexp.MustCompile(`expire_days\s+must\s+be\s+0\s+to\s+999`)},
			{
				Config:      config(f, "synology_security_autoblock", "  enabled = false\n  attempts = 3\n"),
				ExpectError: regexp.MustCompile(`attempts\s+needs\s+enabled\s+=\s+true`),
			},
			{
				// Off in DSM and unset here: DSM would ignore the change.
				Config:      config(f, "synology_security_autoblock", "  attempts = 3\n"),
				ExpectError: regexp.MustCompile(`only\s+while\s+Auto\s+Block\s+is\s+on`),
			},
		},
	})
}

// With the write guard on, Auto Block writes need settings writes allowed.
func TestAutoBlockWriteGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, "SYNOLOGY_ACC_WRITE_PREFIX", acctest.Prefix)),
		Steps: []resource.TestStep{{
			Config:      config(f, "synology_security_autoblock", "  enabled = true\n  attempts = 50\n"),
			ExpectError: regexp.MustCompile(`settings\s+writes\s+are\s+not\s+allowed`),
		}},
	})
}

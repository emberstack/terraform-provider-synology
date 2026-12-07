package accountpolicy_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func policyConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "resource \"synology_user_password_policy\" \"test\" {\n"+body+"}\n")
}

func dsmStrength(f *dsmfake.Fake, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.PasswordStrength()[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM strong_password %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func TestUserPasswordPolicyLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves DSM as it is.
		CheckDestroy: dsmStrength(f, "min_length", 10),
		Steps: []resource.TestStep{
			{
				// Only the configured rules change; the write carries all
				// nine keys.
				Config: policyConfig(f, "  min_length = 10\n  exclude_common_passwords = true\n  strength_rules_enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user_password_policy.test", "id", "password_policy"),
					resource.TestCheckResourceAttr("synology_user_password_policy.test", "min_length", "10"),
					resource.TestCheckResourceAttr("synology_user_password_policy.test", "require_mixed_case", "true"),
					resource.TestCheckResourceAttr("synology_user_password_policy.test", "require_special_character", "false"),
					dsmStrength(f, "min_length", 10),
					dsmStrength(f, "exclude_common_password", true),
					dsmStrength(f, "exclude_history", false),
					dsmStrength(f, "mixed_case", true),
				),
			},
			{
				// An unset rule changed in DSM shows and is not managed.
				PreConfig: func() {
					sp := f.PasswordStrength()
					sp["included_special_char"] = true
					f.SetPasswordStrength(sp)
				},
				Config:           policyConfig(f, "  min_length = 10\n  exclude_common_passwords = true\n  strength_rules_enabled = true\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr("synology_user_password_policy.test", "require_special_character", "true"),
			},
			{
				ResourceName:      "synology_user_password_policy.test",
				ImportState:       true,
				ImportStateId:     "password_policy",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_user_password_policy.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// Turning strength rules off clears them in DSM, and the rules read null;
// turning them on again starts from DSM's dialog defaults.
func TestUserPasswordPolicyOffAndOn(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: policyConfig(f, "  strength_rules_enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("synology_user_password_policy.test", "min_length"),
					resource.TestCheckNoResourceAttr("synology_user_password_policy.test", "require_digit"),
					func(*terraform.State) error {
						if sp := f.PasswordStrength(); len(sp) != 0 {
							return fmt.Errorf("DSM strong_password = %v, want {}", sp)
						}
						return nil
					},
				),
			},
			{
				Config: policyConfig(f, "  strength_rules_enabled = true\n  require_digit = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user_password_policy.test", "require_digit", "true"),
					resource.TestCheckResourceAttr("synology_user_password_policy.test", "require_mixed_case", "false"),
					resource.TestCheckResourceAttr("synology_user_password_policy.test", "min_length", "8"),
					dsmStrength(f, "included_numeric_char", true),
					dsmStrength(f, "min_length", 8),
				),
			},
			{
				// Strength rules with every rule off are refused.
				Config:      policyConfig(f, "  strength_rules_enabled = true\n  require_digit = false\n  exclude_username = false\n"),
				ExpectError: regexp.MustCompile(`Strength rules without a rule`),
			},
		},
	})
}

func TestUserPasswordPolicyValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      policyConfig(f, "  require_digit = true\n"),
				ExpectError: regexp.MustCompile(`Strength rules are not enabled`),
			},
			{
				Config:      policyConfig(f, "  strength_rules_enabled = true\n  min_length = 7\n"),
				ExpectError: regexp.MustCompile(`Invalid min_length`),
			},
			{
				Config:      policyConfig(f, "  strength_rules_enabled = true\n  min_length = 128\n"),
				ExpectError: regexp.MustCompile(`Invalid min_length`),
			},
			{
				Config:        policyConfig(f, ""),
				ResourceName:  "synology_user_password_policy.test",
				ImportState:   true,
				ImportStateId: "password",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})

	if f.Calls("SYNO.Core.User.PasswordPolicy.set") != 0 {
		t.Fatal("a set was sent for an invalid configuration")
	}
}

// A write DSM refuses leaves state with what DSM shows.
func TestUserPasswordPolicyRefusedWrite(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.User.PasswordPolicy.set", 4203) },
				Config:      policyConfig(f, "  strength_rules_enabled = true\n  min_length = 12\n"),
				ExpectError: regexp.MustCompile(`4203`),
			},
			{
				Config: policyConfig(f, "  strength_rules_enabled = true\n  min_length = 12\n"),
				Check:  dsmStrength(f, "min_length", 12),
			},
		},
	})
}

func TestUsernamePolicyDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_username_policy" "p" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_username_policy.p", "common_names.0", "root"),
				resource.TestCheckResourceAttr("data.synology_username_policy.p", "common_names.#", "8"),
			),
		}},
	})
}

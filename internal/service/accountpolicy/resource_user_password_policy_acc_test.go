package accountpolicy_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmaccountpolicy "github.com/emberstack/terraform-provider-synology/internal/dsm/accountpolicy"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccUserPasswordPolicy changes the password strength rules, a setting
// DSM keeps once, and restores them afterwards. Strength rules stay on, so
// the test DSM never accepts weaker passwords than before.
func TestAccUserPasswordPolicy(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmaccountpolicy.Strength, error) {
			return dsmaccountpolicy.PasswordStrength(ctx, c)
		},
		func(ctx context.Context, s dsmaccountpolicy.Strength) error {
			return dsmaccountpolicy.SetPasswordStrength(ctx, c, s)
		})

	before, err := dsmaccountpolicy.PasswordStrength(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}

	common := !before.ExcludeCommon

	dsmShows := func(minLength int64) resource.TestCheckFunc {
		return func(*terraform.State) error {
			s, err := dsmaccountpolicy.PasswordStrength(context.Background(), c)
			if err != nil || !s.Enabled || s.MinLength != minLength || s.ExcludeCommon != common || !s.MinLengthEnabled {
				return fmt.Errorf("DSM strength = %+v, %v; want min_length %d, exclude_common %v", s, err, minLength, common)
			}

			// Unconfigured rules keep their values.
			if s.MixedCase != before.MixedCase || s.Digit != before.Digit || s.HistoryEnabled != before.HistoryEnabled {
				return fmt.Errorf("DSM strength = %+v changed rules the configuration does not set (before %+v)", s, before)
			}

			return nil
		}
	}

	config := func(minLength int) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_user_password_policy" "test" {
  strength_rules_enabled   = true
  min_length_enabled       = true
  min_length               = %d
  exclude_common_passwords = %v
}
`, minLength, common))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: config(10), Check: dsmShows(10)},
			{Config: config(12), Check: dsmShows(12)},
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

// TestAccUsernamePolicyDataSource reads DSM's common user names, changing
// nothing.
func TestAccUsernamePolicyDataSource(t *testing.T) {
	acctest.PreCheck(t)
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`data "synology_username_policy" "p" {}`),
			Check:  resource.TestCheckTypeSetElemAttr("data.synology_username_policy.p", "common_names.*", "admin"),
		}},
	})
}

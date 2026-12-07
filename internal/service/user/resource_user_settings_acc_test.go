package user_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accSettingsConfig(name, password, extra string) string {
	return fmt.Sprintf(`
provider "synology" {}

resource "synology_user" "test" {
  name                = %q
  password_wo         = %q
  password_wo_version = 1
  deletion_protection = false
%s
}
`, name, password, extra)
}

// dsmExpired checks the user's expired value and cannot_chg_passwd as DSM
// reports them.
func dsmExpired(c *client.Client, name, expired string, cannotChange bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		d, err := dsmuser.Get(context.Background(), c, name)
		if err != nil {
			return err
		}

		if d.Expired == nil || *d.Expired != expired || d.CannotChangePassword == nil || *d.CannotChangePassword != cannotChange {
			return fmt.Errorf("DSM expired = %v, cannot_chg_passwd = %v; want %s, %v", d.Expired, d.CannotChangePassword, expired, cannotChange)
		}

		return nil
	}
}

// TestAccUserAccountSettings disables, dates and re-enables a tfacc- user,
// and bars it from changing its password. It signs in as the user only while
// the account is enabled: a disabled account must never be tried.
func TestAccUserAccountSettings(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users)
	name := acctest.Prefix + token
	password := accPassword(t)

	nextYear := time.Now().UTC().AddDate(1, 0, 0)
	date := nextYear.Format("2006-01-02")
	dsmDate := fmt.Sprintf("%d/%d/%d", nextYear.Year(), int(nextYear.Month()), nextYear.Day())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accSettingsConfig(name, password, `  disabled = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "true"),
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", ""),
					resource.TestCheckResourceAttr("synology_user.test", "password_never_expires", "true"),
					dsmExpired(c, name, dsmuser.ExpiredDisabled, false),
				),
			},
			{
				Config: accSettingsConfig(name, password, fmt.Sprintf("  expiration_date = %q", date)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "disabled", "false"),
					resource.TestCheckResourceAttr("synology_user.test", "expiration_date", date),
					dsmExpired(c, name, dsmDate, false),
				),
			},
			{
				Config: accSettingsConfig(name, password, "  disabled = false\n  expiration_date = \"\"\n  cannot_change_password = true\n  password_never_expires = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "cannot_change_password", "true"),
					dsmExpired(c, name, dsmuser.ExpiredNormal, true),
					signedIn(name, password),
				),
			},
			{
				ResourceName:            "synology_user.test",
				ImportState:             true,
				ImportStateId:           name,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password_wo_version", "deletion_protection"},
			},
			{
				Config: accSettingsConfig(name, password, "  cannot_change_password = false"),
				Check:  dsmExpired(c, name, dsmuser.ExpiredNormal, false),
			},
		},
	})
}

// TestAccUserDataSource reads built-in accounts and the provider's own,
// changing nothing.
func TestAccUserDataSource(t *testing.T) {
	acctest.PreCheck(t)
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	self := os.Getenv(provider.EnvUsername)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(fmt.Sprintf(`
data "synology_user" "admin" {
  name = "admin"
}

data "synology_user" "self" {
  name = %q
}
`, self)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_user.admin", "uid"),
				resource.TestCheckResourceAttrSet("data.synology_user.admin", "disabled"),
				resource.TestCheckResourceAttrSet("data.synology_user.admin", "cannot_change_password"),
				resource.TestCheckTypeSetElemAttr("data.synology_user.admin", "groups.*", "administrators"),
				resource.TestCheckResourceAttr("data.synology_user.self", "disabled", "false"),
				resource.TestCheckResourceAttr("data.synology_user.self", "expiration_date", ""),
				resource.TestCheckResourceAttr("data.synology_user.self", "two_factor_enabled", "false"),
				resource.TestCheckTypeSetElemAttr("data.synology_user.self", "groups.*", "administrators"),
				resource.TestCheckTypeSetElemAttr("data.synology_user.self", "groups.*", "users"),
			),
		}},
	})
}

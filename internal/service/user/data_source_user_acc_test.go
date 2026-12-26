package user_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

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

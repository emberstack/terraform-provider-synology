package group_test

import (
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccGroupDataSource reads administrators and users, changing nothing.
func TestAccGroupDataSource(t *testing.T) {
	acctest.PreCheck(t)
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	self := os.Getenv(provider.EnvUsername)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`
data "synology_group" "administrators" {
  name = "administrators"
}

data "synology_group" "users" {
  name = "users"
}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_group.administrators", "gid", "101"),
				resource.TestCheckTypeSetElemAttr("data.synology_group.administrators", "members.*", self),
				resource.TestCheckTypeSetElemAttr("data.synology_group.administrators", "members.*", "admin"),
				resource.TestCheckTypeSetElemAttr("data.synology_group.users", "members.*", "guest"),
			),
		}},
	})
}

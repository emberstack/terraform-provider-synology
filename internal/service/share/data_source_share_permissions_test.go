package share_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestSharePermissionsDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}
	f.SetPermission("media", "local_group", "administrators", "read_write")
	f.SetPermission("media", "local_user", "guest", "read_only")
	f.SetPermission("media", "local_group", "http", "deny")
	f.SetCustomPermission("media", "local_group", "users")

	ds := "data.synology_share_permissions.media"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
data "synology_share_permissions" "media" {
  share = "media"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "users.#", "2"),
					resource.TestCheckResourceAttr(ds, "users.0.name", "admin"),
					resource.TestCheckResourceAttr(ds, "users.0.access", "none"),
					resource.TestCheckResourceAttr(ds, "users.0.effective", "read_write"),
					resource.TestCheckResourceAttr(ds, "users.0.admin", "true"),
					resource.TestCheckResourceAttr(ds, "users.1.access", "read_only"),
					resource.TestCheckResourceAttr(ds, "users.1.effective", "read_only"),
					resource.TestCheckResourceAttr(ds, "groups.#", "3"),
					resource.TestCheckResourceAttr(ds, "groups.0.access", "read_write"),
					resource.TestCheckResourceAttr(ds, "groups.1.access", "deny"),
					resource.TestCheckNoResourceAttr(ds, "groups.1.effective"),
					// A custom permission is reported, not refused.
					resource.TestCheckResourceAttr(ds, "groups.2.name", "users"),
					resource.TestCheckResourceAttr(ds, "groups.2.custom", "true"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
data "synology_share_permissions" "none" {
  share = "nothere"
}
`),
				ExpectError: regexp.MustCompile(`no such shared[[:space:]]+folder`),
			},
		},
	})
}

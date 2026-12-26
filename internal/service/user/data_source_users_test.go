package user_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestUsersDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Users = []map[string]any{
		{"name": "automation", "uid": "1026", "expired": "normal"},
		{"name": "admin", "uid": 1024, "description": "System default user", "email": "", "expired": "now"},
		{"name": "tfacc-dated", "uid": 1027, "expired": "2031/1/5", "2fa_status": true, "passwd_never_expire": false},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_users" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_users.all", "users.#", "3"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.0.disabled", "true"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.0.expiration_date", ""),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.0.password_never_expires", "true"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.2.disabled", "false"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.2.expiration_date", "2031-01-05"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.2.two_factor_enabled", "true"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.2.password_never_expires", "false"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.0.name", "admin"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.0.uid", "1024"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.0.expired", "now"),
				resource.TestCheckResourceAttr("data.synology_users.all", "users.1.uid", "1026"),
				resource.TestCheckNoResourceAttr("data.synology_users.all", "users.1.description"),
			),
		}},
	})
}

package user_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestUserDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Users = append(f.Users, map[string]any{"name": "tfacc-ds", "uid": 1030, "description": "d", "email": "e@example.com", "expired": "2031/1/5", "cannot_chg_passwd": true})
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-g", "gid": 65537, "description": ""})
	f.SetMembers("tfacc-g", "tfacc-ds")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `data "synology_user" "u" { name = "tfacc-ds" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_user.u", "uid", "1030"),
					resource.TestCheckResourceAttr("data.synology_user.u", "description", "d"),
					resource.TestCheckResourceAttr("data.synology_user.u", "expired", "2031/1/5"),
					resource.TestCheckResourceAttr("data.synology_user.u", "disabled", "false"),
					resource.TestCheckResourceAttr("data.synology_user.u", "expiration_date", "2031-01-05"),
					resource.TestCheckResourceAttr("data.synology_user.u", "cannot_change_password", "true"),
					resource.TestCheckResourceAttr("data.synology_user.u", "password_never_expires", "true"),
					resource.TestCheckResourceAttr("data.synology_user.u", "two_factor_enabled", "false"),
					resource.TestCheckResourceAttr("data.synology_user.u", "invitation_pending", "false"),
					resource.TestCheckResourceAttr("data.synology_user.u", "password_change_required", "false"),
					// The fake records the last change on day 20000.
					resource.TestCheckResourceAttr("data.synology_user.u", "password_last_changed", "2024-10-04"),
					resource.TestCheckResourceAttr("data.synology_user.u", "groups.#", "2"),
					resource.TestCheckTypeSetElemAttr("data.synology_user.u", "groups.*", "tfacc-g"),
					resource.TestCheckTypeSetElemAttr("data.synology_user.u", "groups.*", "users"),
				),
			},
			{
				// get matches names case-insensitively; the data source does
				// not.
				Config:      acctest.FakeConfig(f, `data "synology_user" "u" { name = "TFACC-DS" }`),
				ExpectError: regexp.MustCompile(`No such user`),
			},
		},
	})
}

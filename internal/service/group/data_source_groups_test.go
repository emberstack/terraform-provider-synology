package group_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestGroupsDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Groups = []map[string]any{
		{"name": "users", "gid": 100, "description": "System default group"},
		{"name": "administrators", "gid": 101, "description": "System default admin group"},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_groups" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_groups.all", "groups.#", "2"),
				resource.TestCheckResourceAttr("data.synology_groups.all", "groups.0.name", "administrators"),
				resource.TestCheckResourceAttr("data.synology_groups.all", "groups.0.gid", "101"),
				resource.TestCheckResourceAttr("data.synology_groups.all", "groups.0.description", "System default admin group"),
				resource.TestCheckResourceAttr("data.synology_groups.all", "groups.1.name", "users"),
			),
		}},
	})
}

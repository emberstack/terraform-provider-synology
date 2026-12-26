package group_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func TestGroupDataSource(t *testing.T) {
	t.Parallel()

	f := membersFake(t)
	f.SetMembers("tfacc-g", "tfacc-a", "tfacc-b")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
data "synology_group" "g" { name = "tfacc-g" }
data "synology_group" "users" { name = "users" }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_group.g", "gid", "65600"),
					resource.TestCheckResourceAttr("data.synology_group.g", "description", ""),
					resource.TestCheckResourceAttr("data.synology_group.g", "members.#", "2"),
					resource.TestCheckTypeSetElemAttr("data.synology_group.g", "members.*", "tfacc-b"),
					resource.TestCheckResourceAttr("data.synology_group.users", "members.#", "5"),
				),
			},
			{
				Config:      acctest.FakeConfig(f, `data "synology_group" "g" { name = "tfacc-missing" }`),
				ExpectError: regexp.MustCompile(`No such group`),
			},
		},
	})
}

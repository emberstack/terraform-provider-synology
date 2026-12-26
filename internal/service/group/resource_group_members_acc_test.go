package group_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accMembersConfig declares a tfacc- group, two tfacc- users and the group's
// members.
func accMembersConfig(prefix, password string, members ...string) string {
	refs := make([]string, len(members))
	for i, m := range members {
		refs[i] = "synology_user." + m + ".name"
	}

	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_group" "g" {
  name                = "%[1]s-g"
  deletion_protection = false
}

resource "synology_user" "u1" {
  name                = "%[1]s-u1"
  password_wo         = %[2]q
  password_wo_version = 1
  deletion_protection = false
}

resource "synology_user" "u2" {
  name                = "%[1]s-u2"
  password_wo         = %[2]q
  password_wo_version = 1
  deletion_protection = false
}

resource "synology_group_members" "test" {
  group   = synology_group.g.name
  members = [%[3]s]
}
`, prefix, password, strings.Join(refs, ", ")))
}

func dsmMembersLive(c *client.Client, group string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := dsmgroup.Members(context.Background(), c, group)
		if err != nil {
			return err
		}

		slices.Sort(got)
		if !slices.Equal(got, want) {
			return fmt.Errorf("DSM members of %s = %v, want %v", group, got, want)
		}

		return nil
	}
}

// TestAccGroupMembers manages the members of a tfacc- group of tfacc-
// users, and checks that DSM shows each change at once.
func TestAccGroupMembers(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Groups, acctest.Users)
	prefix := acctest.Prefix + token
	password := acctest.Password(t)
	group, u1, u2 := prefix+"-g", prefix+"-u1", prefix+"-u2"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accMembersConfig(prefix, password, "u1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_group_members.test", "members.#", "1"),
					resource.TestCheckResourceAttrSet("synology_group_members.test", "group_gid"),
					dsmMembersLive(c, group, u1),
				),
			},
			{
				Config: accMembersConfig(prefix, password, "u1", "u2"),
				Check:  dsmMembersLive(c, group, u1, u2),
			},
			{
				Config: accMembersConfig(prefix, password, "u2"),
				Check:  dsmMembersLive(c, group, u2),
			},
			{
				ResourceName:      "synology_group_members.test",
				ImportState:       true,
				ImportStateId:     group,
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_group_members.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Removing the resource leaves the members in DSM.
				Config: strings.Split(accMembersConfig(prefix, password, "u2"), `resource "synology_group_members" "test"`)[0],
				Check:  dsmMembersLive(c, group, u2),
			},
		},
	})
}

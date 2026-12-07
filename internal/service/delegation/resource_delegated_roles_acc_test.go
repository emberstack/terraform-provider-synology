package delegation_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmdelegation "github.com/emberstack/terraform-provider-synology/internal/dsm/delegation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accRolesConfig(prefix, password string, userRoles, groupRoles []string) string {
	list := func(roles []string) string {
		quoted := make([]string, len(roles))
		for i, r := range roles {
			quoted[i] = fmt.Sprintf("%q", r)
		}

		return strings.Join(quoted, ", ")
	}

	return fmt.Sprintf(`
provider "synology" {}

resource "synology_user" "u" {
  name                = "%[1]s-u"
  password_wo         = %[2]q
  password_wo_version = 1
  deletion_protection = false
}

resource "synology_group" "g" {
  name                = "%[1]s-g"
  deletion_protection = false
}

resource "synology_delegated_roles" "user" {
  principal_type = "user"
  name           = synology_user.u.name
  roles          = [%[3]s]
}

resource "synology_delegated_roles" "group" {
  principal_type = "group"
  name           = synology_group.g.name
  roles          = [%[4]s]
}
`, prefix, password, list(userRoles), list(groupRoles))
}

func dsmRolesLive(c *client.Client, typ, name string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := dsmdelegation.Get(context.Background(), c, typ, name)
		if err != nil {
			return err
		}

		slices.Sort(want)
		if !slices.Equal(got, want) && (len(got) != 0 || len(want) != 0) {
			return fmt.Errorf("DSM roles of %s %s = %v, want %v", typ, name, got, want)
		}

		return nil
	}
}

// TestAccDelegatedRoles delegates roles to a tfacc- user and group, changes
// them, imports them, and checks that destroy removes them.
func TestAccDelegatedRoles(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users, acctest.Groups)
	prefix := acctest.Prefix + token
	user, group := prefix+"-u", prefix+"-g"

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	password := "Tf#9" + hex.EncodeToString(b)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accRolesConfig(prefix, password, []string{"system_monitoring"}, []string{"shared_folder"}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_delegated_roles.user", "id", "user:"+user),
					dsmRolesLive(c, "user", user, "system_monitoring"),
					dsmRolesLive(c, "group", group, "shared_folder"),
				),
			},
			{
				Config: accRolesConfig(prefix, password, []string{"system_monitoring", "service"}, []string{"shared_folder"}),
				Check:  dsmRolesLive(c, "user", user, "service", "system_monitoring"),
			},
			{
				ResourceName:      "synology_delegated_roles.user",
				ImportState:       true,
				ImportStateId:     "user:" + user,
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_delegated_roles.group",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Destroying the roles leaves the principals without any.
				Config: strings.Split(accRolesConfig(prefix, password, nil, nil), `resource "synology_delegated_roles" "user"`)[0],
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRolesLive(c, "user", user),
					dsmRolesLive(c, "group", group),
				),
			},
		},
	})
}

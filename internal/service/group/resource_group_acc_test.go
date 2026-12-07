package group_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accGroupConfig(name, description string) string {
	return fmt.Sprintf(`
provider "synology" {}

resource "synology_group" "test" {
  name                = %q
  description         = %q
  deletion_protection = false
}
`, name, description)
}

// TestAccGroup runs the synology_group lifecycle on a tfacc- group it creates
// and deletes.
func TestAccGroup(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Groups)
	name := acctest.Prefix + token

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			_, found, err := dsmgroup.Find(context.Background(), c, name)
			if err != nil {
				return err
			}

			if found {
				return fmt.Errorf("group %s still exists", name)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: accGroupConfig(name, "created by an acceptance test"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_group.test", "name", name),
					resource.TestCheckResourceAttr("synology_group.test", "description", "created by an acceptance test"),
					resource.TestCheckResourceAttrSet("synology_group.test", "gid"),
				),
			},
			{
				Config: accGroupConfig(name, ""),
				Check:  resource.TestCheckResourceAttr("synology_group.test", "description", ""),
			},
			{
				// An imported group is protected.
				ResourceName:            "synology_group.test",
				ImportState:             true,
				ImportStateId:           name,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				Config: fmt.Sprintf(`
provider "synology" {}

resource "synology_group" "test" {
  name = %q
}
`, name),
				ResourceName:    "synology_group.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

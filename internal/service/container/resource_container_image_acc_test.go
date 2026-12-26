package container_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccContainerImage pulls an allow-listed image no other test uses,
// imports it, pulls it again, and deletes it.
func TestAccContainerImage(t *testing.T) {
	const repo, tag = "busybox", "1.36.1"

	acctest.ImageCleanup(t, repo, tag)
	c, _ := acctest.Setup(t)
	ctx := context.Background()

	config := func(trigger string) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_container_image" "test" {
  repository          = %q
  tag                 = %q
  pull_triggers       = { n = %q }
  deletion_protection = false
}

data "synology_container_images" "all" {
  depends_on = [synology_container_image.test]
}
`, repo, tag, trigger))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			if _, found, err := dsmcontainer.FindImage(ctx, c, repo, tag); err != nil || found {
				return fmt.Errorf("image %s:%s: found %v, %v", repo, tag, found, err)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config("1"),
				Check: resource.ComposeTestCheckFunc(
					func(s *terraform.State) error {
						img, found, err := dsmcontainer.FindImage(ctx, c, repo, tag)
						if err != nil || !found {
							return fmt.Errorf("image %s:%s: found %v, %v", repo, tag, found, err)
						}

						return resource.TestCheckResourceAttr("synology_container_image.test", "image_id", img.ID)(s)
					},
					resource.TestCheckResourceAttrSet("synology_container_image.test", "digest"),
					resource.TestCheckResourceAttrSet("synology_container_image.test", "size"),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_images.all", "images.*", map[string]string{
						"repository": repo, "tags.0": tag,
					}),
				),
			},
			{
				ResourceName: "synology_container_image.test", ImportState: true, ImportStateId: repo + ":" + tag, ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "repository", ImportStateVerifyIgnore: []string{"pull_triggers", "deletion_protection", "timeouts"},
			},
			{
				Config: config("2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_container_image.test", plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

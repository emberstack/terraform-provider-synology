package container_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccContainerRegistry creates a registry entry for a registry that does
// not exist, changes it, sends a new password, and imports it, without
// touching Docker Hub's entry or the active registry.
func TestAccContainerRegistry(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ContainerRegistries)
	ctx := context.Background()

	name := acctest.Prefix + token + "-reg"

	before, err := dsmcontainer.Registries(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	hub, _ := before.Find("Docker Hub")

	untouched := func(*terraform.State) error {
		l, err := dsmcontainer.Registries(ctx, c)
		if err != nil {
			return err
		}

		if now, _ := l.Find("Docker Hub"); l.Using != before.Using || now != hub {
			return fmt.Errorf("Docker Hub entry %+v, active %s; want %+v, %s", now, l.Using, hub, before.Using)
		}

		return nil
	}

	config := func(url string, trust bool, version int) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_container_registry" "test" {
  name                = %q
  url                 = %q
  username            = "tfacc-user"
  password_wo         = "tfacc-password-%d"
  password_wo_version = %d
  trust_self_signed   = %t
}

data "synology_container_registries" "all" {
  depends_on = [synology_container_registry.test]
}
`, name, url, version, version, trust))
	}

	dsmRegistry := func(url string, trust bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			l, err := dsmcontainer.Registries(ctx, c)
			r, found := l.Find(name)

			if err != nil || !found || r.URL != url || deref(r.Username) != "tfacc-user" || r.TrustSelfSigned != trust {
				return fmt.Errorf("registry %s = %+v, %v, %v", name, r, found, err)
			}

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: resource.ComposeTestCheckFunc(untouched, func(*terraform.State) error {
			l, err := dsmcontainer.Registries(ctx, c)
			if _, found := l.Find(name); err != nil || found {
				return fmt.Errorf("registry %s: found %v, %v", name, found, err)
			}

			return nil
		}),
		Steps: []resource.TestStep{
			{
				Config: config("https://registry.example.com", false, 1),
				Check: resource.ComposeTestCheckFunc(
					dsmRegistry("https://registry.example.com", false), untouched,
					resource.TestCheckResourceAttr("data.synology_container_registries.all", "active", before.Using),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_registries.all", "registries.*", map[string]string{
						"name": name, "username": "tfacc-user", "builtin": "false", "active": "false",
					}),
				),
			},
			{
				ResourceName: "synology_container_registry.test", ImportState: true, ImportStateId: name, ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "name", ImportStateVerifyIgnore: []string{"password_wo_version"},
			},
			{Config: config("https://registry.example.com", true, 1), Check: resource.ComposeTestCheckFunc(dsmRegistry("https://registry.example.com", true), untouched)},
			{Config: config("https://registry2.example.com", true, 1), Check: resource.ComposeTestCheckFunc(dsmRegistry("https://registry2.example.com", true), untouched)},
			{Config: config("https://registry2.example.com", true, 2), Check: resource.ComposeTestCheckFunc(dsmRegistry("https://registry2.example.com", true), untouched)},
		},
	})
}

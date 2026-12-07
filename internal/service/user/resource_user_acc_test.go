package user_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accPassword returns a random password with upper and lower case, digits and
// a symbol, for a throwaway tfacc- user. Tests never log it.
func accPassword(t *testing.T) string {
	t.Helper()

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	return "Tf#" + hex.EncodeToString(b)
}

// signedIn checks that DSM holds password for the user name by signing in as
// that user. DSM checks the password before it decides whether the account
// may sign in: a wrong password answers 400, while a right one answers 402
// for an account that may not sign in (a new user without admin rights), so
// both a session and 402 prove the password. A failed sign-in may count
// towards Auto Block for the runner's address, so this signs in only with the
// password the provider sent.
func signedIn(name, password string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		cfg, err := provider.ClientConfigFromEnv(os.LookupEnv)
		if err != nil {
			return err
		}

		cfg.Username, cfg.Password, cfg.ShapeDir = name, client.NewSecret(password), ""

		c, err := client.New(cfg)
		if err != nil {
			return err
		}

		ctx := context.Background()
		defer func() { _ = c.Close(ctx) }()

		// Any authenticated call signs in first; the list itself may be
		// refused for a user without admin rights.
		var data json.RawMessage

		err = c.Call(ctx, dsmuser.MethodList, client.Params{"offset": 0, "limit": 1}, &data)

		var (
			authErr *client.AuthError
			notSent *client.NotSentError
		)

		switch {
		case err == nil:
			return nil
		case errors.As(err, &authErr) && authErr.Code == 402:
			return nil
		case errors.As(err, &notSent):
			return fmt.Errorf("signing in as %s with the password the provider sent: %w", name, err)
		default:
			// Signed in; DSM refused the list itself.
			return nil
		}
	}
}

func accUserConfig(name, description, email, password string, version int) string {
	return fmt.Sprintf(`
provider "synology" {}

resource "synology_user" "test" {
  name                = %q
  description         = %q
  email               = %q
  password_wo         = %q
  password_wo_version = %d
  deletion_protection = false
}
`, name, description, email, password, version)
}

// TestAccUser runs the synology_user lifecycle on a tfacc- user it creates and
// deletes. It signs in as that user twice: after an update without a
// password, which proves create stored it and the update kept it, and after
// the rotation.
func TestAccUser(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users)
	name := acctest.Prefix + token

	first, second := accPassword(t), accPassword(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			_, found, err := dsmuser.Find(context.Background(), c, name)
			if err != nil {
				return err
			}

			if found {
				return fmt.Errorf("user %s still exists", name)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: accUserConfig(name, "created by an acceptance test", "tfacc@example.com", first, 1),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "name", name),
					resource.TestCheckResourceAttr("synology_user.test", "description", "created by an acceptance test"),
					resource.TestCheckResourceAttr("synology_user.test", "email", "tfacc@example.com"),
					resource.TestCheckResourceAttrSet("synology_user.test", "uid"),
				),
			},
			{
				// Clears description and email with a set that carries no
				// password.
				Config: accUserConfig(name, "", "", first, 1),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "description", ""),
					resource.TestCheckResourceAttr("synology_user.test", "email", ""),
					signedIn(name, first),
				),
			},
			{
				Config: accUserConfig(name, "", "", second, 2),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("synology_user.test", "password_wo_version", "2"),
					signedIn(name, second),
				),
			},
			{
				ResourceName:            "synology_user.test",
				ImportState:             true,
				ImportStateId:           name,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password_wo_version", "deletion_protection"},
			},
			{
				Config:          fmt.Sprintf("provider \"synology\" {}\n\nresource \"synology_user\" \"test\" {\n  name = %q\n}\n", name),
				ResourceName:    "synology_user.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

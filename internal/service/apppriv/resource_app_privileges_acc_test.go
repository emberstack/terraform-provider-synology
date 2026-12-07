package apppriv_test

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
	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// The test writes rules for FTP, whose service is off on the test DSM and
// whose only rule there is the default, which it never touches.

func accPrivConfig(prefix, password, rules string) string {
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

resource "synology_app_privileges" "ftp" {
  app_id = "SYNO.FTP"
%[3]s
}
`, prefix, password, rules)
}

// dsmRulesLive checks FTP's rules for the test's principals, and that the
// default rule is still there.
func dsmRulesLive(c *client.Client, prefix string, want map[string]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		rules, err := dsmapppriv.Rules(context.Background(), c, "SYNO.FTP")
		if err != nil {
			return err
		}

		got := map[string]string{}
		everyone := false

		for _, r := range rules {
			if r.Type == dsmapppriv.TypeEveryone {
				everyone = slices.Equal(r.AllowIP, []string{dsmapppriv.AnyAddress})
			}

			if strings.HasPrefix(r.Name, prefix) {
				got[r.Type+":"+r.Name] = "allow=" + strings.Join(r.AllowIP, ",") + ";deny=" + strings.Join(r.DenyIP, ",")
			}
		}

		if !everyone {
			return fmt.Errorf("the default rule of SYNO.FTP changed")
		}

		if fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM rules = %v, want %v", got, want)
		}

		return nil
	}
}

// TestAccAppPrivileges allows a tfacc- user and denies a tfacc- group on
// FTP, gives the user address rules, imports, and leaves the rules on
// destroy; the sweeps delete the principals, and DSM drops their rules.
func TestAccAppPrivileges(t *testing.T) {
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
				Config: accPrivConfig(prefix, password, `
  users  = { (synology_user.u.name) = { access = "allow" } }
  groups = { (synology_group.g.name) = { access = "deny" } }
`),
				Check: dsmRulesLive(c, prefix, map[string]string{
					"user:" + user:   "allow=0.0.0.0;deny=",
					"group:" + group: "allow=;deny=0.0.0.0",
				}),
			},
			{
				Config: accPrivConfig(prefix, password, `
  users = {
    (synology_user.u.name) = {
      access    = "custom"
      allow_ips = ["192.0.2.0/255.255.255.0"]
      deny_ips  = ["198.51.100.7"]
    }
  }
`),
				Check: dsmRulesLive(c, prefix, map[string]string{
					"user:" + user: "allow=192.0.2.0/255.255.255.0;deny=198.51.100.7",
				}),
			},
			{
				ResourceName:      "synology_app_privileges.ftp",
				ImportState:       true,
				ImportStateId:     "SYNO.FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_app_privileges.ftp",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// An empty policy removes the rules.
				Config: accPrivConfig(prefix, password, ""),
				Check:  dsmRulesLive(c, prefix, map[string]string{}),
			},
		},
	})
}

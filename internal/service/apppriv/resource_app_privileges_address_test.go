package apppriv_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// IPv6 entries and networks are accepted as DSM's dialog takes them.
func TestAppPrivilegesIPv6(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: privConfig(f, "SYNO.SDS.App.FileStation3.Instance", `
  groups = { "tfacc-g" = { access = "custom", deny_ips = ["2001:db8::/32", "2001:db8::1"] } }
`),
			Check: dsmRule(f, "SYNO.SDS.App.FileStation3.Instance", "group", "tfacc-g", "allow=;deny=2001:db8::/32,2001:db8::1"),
		}},
	})
}

// Addresses DSM would store in another form are refused at plan time: the
// read-back would never match. TestCanonicalAddress covers the forms.
func TestAppPrivilegesAddressForm(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      privConfig(f, "SYNO.FTP", `  users = { "tfacc-u" = { access = "custom", allow_ips = ["2001:DB8::1"] } }`),
				ExpectError: regexp.MustCompile(`(?s)not in the form DSM stores.*write\s+"2001:db8::1"`),
			},
			{
				// DSM keeps host bits under a mask or a prefix, and a
				// /255.255.255.255 mask.
				Config: privConfig(f, "SYNO.FTP",
					`  users = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.5/255.255.255.0", "192.0.2.1/255.255.255.255", "2001:db8:1::5/64"] } }`),
				Check: resource.TestCheckResourceAttr(privAddress, "users.tfacc-u.allow_ips.#", "3"),
			},
		},
	})
}

// An address known only at apply does not fail validation: the rule is
// checked once every value is known.
func TestAppPrivilegesUnknownAddress(t *testing.T) {
	t.Parallel()

	f := privFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "terraform_data" "ip" {
  input = "198.51.100.7"
}

resource "synology_app_privileges" "test" {
  app_id = "SYNO.FTP"
  users  = { "tfacc-u" = { access = "custom", allow_ips = ["192.0.2.1", terraform_data.ip.output] } }
}
`),
			Check: dsmRule(f, "SYNO.FTP", "user", "tfacc-u", "allow=192.0.2.1,198.51.100.7;deny="),
		}},
	})
}

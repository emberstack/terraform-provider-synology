package security_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const rulesAPI = "SYNO.Core.Security.AutoBlock.Rules"

func listed(f *dsmfake.Fake, list string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.AutoBlockEntries(list); !slices.Equal(got, want) {
			return fmt.Errorf("DSM %s list = %v, want %v", list, got, want)
		}

		return nil
	}
}

func entries(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, body)
}

const allowAndDeny = `
resource "synology_security_autoblock_entry" "allow" {
  list    = "allow"
  address = "198.51.100.7"
}

resource "synology_security_autoblock_entry" "deny" {
  list        = "deny"
  address     = "203.0.113.9"
  expire_days = 1
}
`

func TestSecurityAutoBlockEntryLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(listed(f, "allow"), listed(f, "deny")),
		Steps: []resource.TestStep{
			{
				Config: entries(f, allowAndDeny),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_autoblock_entry.allow", "id", "allow/198.51.100.7"),
					resource.TestCheckResourceAttrSet("synology_security_autoblock_entry.allow", "created_at"),
					resource.TestCheckNoResourceAttr("synology_security_autoblock_entry.allow", "expires_at"),
					resource.TestCheckResourceAttr("synology_security_autoblock_entry.deny", "id", "deny/203.0.113.9"),
					resource.TestCheckResourceAttrSet("synology_security_autoblock_entry.deny", "expires_at"),
					listed(f, "allow", "198.51.100.7"),
					listed(f, "deny", "203.0.113.9"),
				),
			},
			{
				ResourceName:      "synology_security_autoblock_entry.allow",
				ImportState:       true,
				ImportStateId:     "allow/198.51.100.7",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_security_autoblock_entry.allow",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:      "synology_security_autoblock_entry.deny",
				ImportState:       true,
				ImportStateId:     "deny/203.0.113.9",
				ImportStateVerify: true,
			},
			{
				ResourceName:  "synology_security_autoblock_entry.allow",
				ImportState:   true,
				ImportStateId: "block/198.51.100.7",
				ExpectError:   regexp.MustCompile(`ID\s+.<list>/<address>`),
			},
			{
				// Removed in DSM: the entry leaves state and is created again.
				PreConfig: func() { f.RemoveAutoBlockEntry("allow", "198.51.100.7") },
				Config:    entries(f, allowAndDeny),
				Check:     listed(f, "allow", "198.51.100.7"),
			},
			{
				// A subnet on the allow list; changing the address replaces the
				// entry.
				Config: entries(f, `
resource "synology_security_autoblock_entry" "allow" {
  list    = "allow"
  address = "198.51.100.0/24"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(listed(f, "allow", "198.51.100.0/24"), listed(f, "deny")),
			},
			{
				// An entry on the allow list can expire too.
				Config: entries(f, `
resource "synology_security_autoblock_entry" "allow" {
  list        = "allow"
  address     = "198.51.100.0/24"
  expire_days = 7
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_autoblock_entry.allow", "expire_days", "7"),
					resource.TestCheckResourceAttrSet("synology_security_autoblock_entry.allow", "expires_at"),
					listed(f, "allow", "198.51.100.0/24"),
				),
			},
		},
	})
}

// An address either list holds is refused, never adopted.
func TestSecurityAutoBlockEntryRefusesListed(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddAutoBlockEntry("deny", "198.51.100.7")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: entries(f, `
resource "synology_security_autoblock_entry" "allow" {
  list    = "allow"
  address = "198.51.100.7"
}
`),
			ExpectError: regexp.MustCompile(`Auto\s+Block's\s+deny\s+list\s+already\s+holds\s+"198.51.100.7".\s+Import\s+it`),
		}},
	})

	if n := f.Calls(rulesAPI + ".create"); n != 0 {
		t.Errorf("%d create calls; a listed address is never written", n)
	}
}

func TestSecurityAutoBlockEntryValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		list, address, extra, want string
	}{
		"bad list":        {"block", "198.51.100.7", "", `list\s+is\s+.allow.\s+or\s+.deny.`},
		"host name":       {"allow", "nas.example.com", "", `not\s+an\s+IPv4\s+or\s+IPv6\s+address`},
		"range":           {"allow", "198.51.100.1~198.51.100.9", "", `ranges\s+and\s+host\s+names\s+are\s+not\s+supported`},
		"subnet to deny":  {"deny", "198.51.100.0/24", "", `single\s+addresses\s+only`},
		"ipv6 spelling":   {"allow", "2001:DB8::7", "", `as\s+DSM\s+lists\s+it,\s+"2001:db8::7"`},
		"ipv6 zeros":      {"deny", "2001:db8:0:0::8", "", `as\s+DSM\s+lists\s+it,\s+"2001:db8::8"`},
		"ipv6 subnet":     {"allow", "2001:DB8:A::/48", "", `as\s+DSM\s+lists\s+it,\s+"2001:db8:a::/48"`},
		"expiry too long": {"deny", "198.51.100.7", "expire_days = 1000", `expire_days\s+must\s+be\s+between\s+1\s+and\s+999`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: entries(f, fmt.Sprintf("resource \"synology_security_autoblock_entry\" \"e\" {\n  list = %q\n  address = %q\n  %s\n}\n",
						tc.list, tc.address, tc.extra)),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// DSM keeps the host bits of a subnet, so one is taken as it is written.
func TestSecurityAutoBlockEntrySubnetHostBits(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: entries(f, `
resource "synology_security_autoblock_entry" "v4" {
  list    = "allow"
  address = "198.51.100.7/24"
}
`),
			Check: listed(f, "allow", "198.51.100.7/24"),
		}},
	})
}

// A create whose reply is lost is read back and kept, with a warning; it is
// never sent twice.
func TestSecurityAutoBlockEntryLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce(rulesAPI+".create", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: entries(f, allowAndDeny),
			Check: resource.ComposeAggregateTestCheckFunc(
				listed(f, "allow", "198.51.100.7"),
				calls(f, rulesAPI+".create", 2),
			),
		}},
	})
}

// A refused create saves nothing.
func TestSecurityAutoBlockEntryRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce(rulesAPI+".create", 120)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: entries(f, `
resource "synology_security_autoblock_entry" "allow" {
  list    = "allow"
  address = "198.51.100.7"
}
`),
			ExpectError: regexp.MustCompile(`Adding\s+DSM\s+Auto\s+Block\s+entry`),
		}},
	})

	if got := f.AutoBlockEntries("allow"); len(got) != 0 {
		t.Errorf("allow list = %v after a refused create", got)
	}
}

// With the write guard on, only documentation addresses are written.
func TestSecurityAutoBlockEntryWriteGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, "SYNOLOGY_ACC_WRITE_PREFIX", acctest.Prefix)),
		Steps: []resource.TestStep{{
			Config: entries(f, `
resource "synology_security_autoblock_entry" "allow" {
  list    = "allow"
  address = "172.17.0.7"
}
`),
			ExpectError: regexp.MustCompile(`address\s+"172\.17\.0\.7"\s+is\s+not\s+inside\s+a\s+documentation\s+range`),
		}},
	})
}

// Long lists are read page by page.
func TestSecurityAutoBlockEntryPaging(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	for i := range 600 {
		f.AddAutoBlockEntry("allow", fmt.Sprintf("2001:db8::%x", i+1))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: entries(f, `
resource "synology_security_autoblock_entry" "allow" {
  list    = "allow"
  address = "2001:db8:1::1"
}
`),
			// 601 entries: two pages for the read-back.
			Check: resource.ComposeAggregateTestCheckFunc(
				calls(f, rulesAPI+".list", 2),
				resource.TestCheckResourceAttr("synology_security_autoblock_entry.allow", "address", "2001:db8:1::1"),
			),
		}, {
			// The 550th entry, on the second page.
			ResourceName:  "synology_security_autoblock_entry.allow",
			ImportState:   true,
			ImportStateId: "allow/2001:db8::226",
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				if states[0].Attributes["address"] != "2001:db8::226" {
					return fmt.Errorf("imported %v", states[0].Attributes)
				}

				return nil
			},
		}},
	})
}

// An entry DSM drops between the plan and the destroy, as when a block
// expires, is gone already: DSM's "not listed" is no error.
func TestSecurityAutoBlockEntryGoneBeforeDestroy(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: entries(f, allowAndDeny)},
			{
				Config: entries(f, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.RemoveAutoBlockEntry("deny", "203.0.113.9") })},
				},
				Check: resource.ComposeAggregateTestCheckFunc(listed(f, "allow"), listed(f, "deny"), calls(f, rulesAPI+".delete", 2)),
			},
		},
	})
}

package security_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// Settings tests change the test DSM's Security settings and put them back
// (acctest.*Snapshot). Auto Block and Account Protection are on only for
// one step each: a failed sign-in while they are on would block or lock the
// tests out.

func live(typ, body string) string {
	return acctest.LiveConfig("resource \"" + typ + "\" \"test\" {\n" + body + "}\n")
}

func importSteps(name, id string) []resource.TestStep {
	return []resource.TestStep{
		{ResourceName: name, ImportState: true, ImportStateId: id, ImportStateVerify: true},
		{ResourceName: name, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
	}
}

func TestAccSecurityAutoBlock(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.AutoBlockSnapshot(t, c)

	steps := []resource.TestStep{
		{
			Config: live("synology_security_autoblock", "  enabled = true\n  attempts = 50\n  within_minutes = 1\n  expire_days = 3\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("synology_security_autoblock.test", "enabled", "true"),
				resource.TestCheckResourceAttr("synology_security_autoblock.test", "attempts", "50"),
				resource.TestCheckResourceAttr("synology_security_autoblock.test", "within_minutes", "1"),
				resource.TestCheckResourceAttr("synology_security_autoblock.test", "expire_days", "3"),
			),
		},
		{
			// Off again at once; the rest of the test runs with Auto Block off.
			// While off, DSM shows its defaults.
			Config: live("synology_security_autoblock", "  enabled = false\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("synology_security_autoblock.test", "enabled", "false"),
				resource.TestCheckResourceAttrSet("synology_security_autoblock.test", "attempts"),
			),
		},
	}
	steps = append(steps, importSteps("synology_security_autoblock.test", "autoblock")...)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		// Destroy leaves DSM as it is.
		CheckDestroy: func(*terraform.State) error {
			s, err := dsmsecurity.GetAutoBlock(context.Background(), c)
			if err != nil || s.Enabled == nil || *s.Enabled {
				return fmt.Errorf("after destroy, DSM Auto Block enabled = %v, %v; want it kept off", s.Enabled, err)
			}

			return nil
		},
		Steps: steps,
	})
}

const (
	accAllow = "198.51.100.7"
	accDeny  = "203.0.113.9"
	accTaken = "198.51.100.8"
)

func TestAccSecurityAutoBlockEntry(t *testing.T) {
	c, _ := acctest.Setup(t)
	acctest.ClearAutoBlockEntries(t, c, accAllow, accDeny, accTaken)

	config := acctest.LiveConfig(`
resource "synology_security_autoblock_entry" "allow" {
  list    = "allow"
  address = "` + accAllow + `"
}

resource "synology_security_autoblock_entry" "deny" {
  list        = "deny"
  address     = "` + accDeny + `"
  expire_days = 1
}
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			for list, address := range map[string]string{"allow": accAllow, "deny": accDeny} {
				if _, found, err := dsmsecurity.FindEntry(context.Background(), c, list, address); err != nil || found {
					return fmt.Errorf("%s still on the %s list (%v)", address, list, err)
				}
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_autoblock_entry.allow", "id", "allow/"+accAllow),
					resource.TestCheckResourceAttrSet("synology_security_autoblock_entry.allow", "created_at"),
					resource.TestCheckNoResourceAttr("synology_security_autoblock_entry.allow", "expires_at"),
					resource.TestCheckResourceAttrSet("synology_security_autoblock_entry.deny", "expires_at"),
				),
			},
			{ResourceName: "synology_security_autoblock_entry.allow", ImportState: true, ImportStateId: "allow/" + accAllow, ImportStateVerify: true},
			{ResourceName: "synology_security_autoblock_entry.allow", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				ResourceName: "synology_security_autoblock_entry.deny", ImportState: true, ImportStateId: "deny/" + accDeny,
				ImportStateVerify: true,
			},
			{
				// An address put on a list outside Terraform is refused, not
				// adopted.
				PreConfig: func() {
					if err := dsmsecurity.AddEntry(context.Background(), c, dsmsecurity.ListAllow, accTaken, 0); err != nil {
						t.Fatalf("adding %s in DSM: %v", accTaken, err)
					}
				},
				Config: config + `
resource "synology_security_autoblock_entry" "taken" {
  list    = "allow"
  address = "` + accTaken + `"
}
`,
				ExpectError: regexp.MustCompile(`already\s+holds\s+"` + regexp.QuoteMeta(accTaken) + `"`),
			},
		},
	})
}

func TestAccSecurityAccountProtection(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.AccountProtectionSnapshot(t, c)

	steps := []resource.TestStep{
		{
			Config: live("synology_security_account_protection", "  enabled = true\n  untrusted_attempts = 50\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("synology_security_account_protection.test", "enabled", "true"),
				resource.TestCheckResourceAttr("synology_security_account_protection.test", "untrusted_attempts", "50"),
				resource.TestCheckResourceAttrSet("synology_security_account_protection.test", "trusted_lock_minutes"),
			),
		},
		{
			Config: live("synology_security_account_protection", "  enabled = false\n  untrusted_attempts = 40\n  trusted_within_minutes = 2\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("synology_security_account_protection.test", "enabled", "false"),
				resource.TestCheckResourceAttr("synology_security_account_protection.test", "untrusted_attempts", "40"),
				resource.TestCheckResourceAttr("synology_security_account_protection.test", "trusted_within_minutes", "2"),
			),
		},
	}
	steps = append(steps, importSteps("synology_security_account_protection.test", "account_protection")...)

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: acctest.LiveFactories(), Steps: steps})
}

// TestAccSecurityDoSProtection changes only the pppoe adapter, which the
// test DSM has but does not use: DoS protection on the adapter the tests
// reach DSM through could slow them.
func TestAccSecurityDoSProtection(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.DoSSnapshot(t, c)

	steps := []resource.TestStep{
		{
			Config: live("synology_security_dos_protection", "  adapters = { pppoe = true }\n"),
			Check:  resource.TestCheckResourceAttr("synology_security_dos_protection.test", "adapters.pppoe", "true"),
		},
		{
			Config: live("synology_security_dos_protection", "  adapters = { pppoe = false }\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("synology_security_dos_protection.test", "adapters.%", "1"),
				resource.TestCheckResourceAttr("synology_security_dos_protection.test", "adapters.pppoe", "false"),
			),
		},
		{
			ResourceName: "synology_security_dos_protection.test", ImportState: true, ImportStateId: "dos_protection",
			ImportStateVerify: true, ImportStateVerifyIgnore: []string{"adapters"},
		},
		{
			ResourceName: "synology_security_dos_protection.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
			Config: live("synology_security_dos_protection", ""),
		},
	}

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: acctest.LiveFactories(), Steps: steps})
}

// TestAccSecurityAdvisor moves the scan schedule and the brute-force
// thresholds and puts them back. It never starts a scan.
func TestAccSecurityAdvisor(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.AdvisorSnapshot(t, c)
	acctest.AlertSnapshot(t, c, "brute_force_attack", "BruteForceAttack")

	a, err := dsmsecurity.GetAdvisor(context.Background(), c)
	if err != nil || a.Hour == nil {
		t.Fatalf("reading Security Advisor: %v", err)
	}

	hour := (*a.Hour + 12) % 24

	advisor := func(minute int) string {
		return fmt.Sprintf(`
resource "synology_security_advisor" "test" {
  schedule_enabled  = true
  schedule_weekdays = [1, 3]
  schedule_hour     = %d
  schedule_minute   = %d
}

resource "synology_security_advisor_alert" "test" {
  analyzer   = "brute_force_attack"
  label      = "BruteForceAttack"
  thresholds = { thresh_fails = 20, thresh_minutes = %d }
}
`, hour, minute, 10+minute%2)
	}

	steps := []resource.TestStep{
		{
			Config: acctest.LiveConfig(advisor(7)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_hour", fmt.Sprint(hour)),
				resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_minute", "7"),
				resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_weekdays.#", "2"),
				resource.TestCheckResourceAttrSet("synology_security_advisor.test", "baseline"),
				resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "thresholds.thresh_fails", "20"),
				resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "thresholds.thresh_minutes", "11"),
			),
		},
		{
			Config: acctest.LiveConfig(advisor(8)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_minute", "8"),
				resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "thresholds.thresh_minutes", "10"),
			),
		},
	}
	steps = append(steps, importSteps("synology_security_advisor.test", "security_advisor")...)
	steps = append(steps, importSteps("synology_security_advisor_alert.test", "brute_force_attack/BruteForceAttack")...)

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: acctest.LiveFactories(), Steps: steps})
}

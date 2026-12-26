package security_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const smartBlockAPI = "SYNO.Core.SmartBlock"

func TestSecurityAccountProtectionLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dsmHas(f, smartBlockAPI, "enabled", true),
		Steps: []resource.TestStep{
			{
				Config: config(f, "synology_security_account_protection", "  enabled = true\n  untrusted_attempts = 50\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_account_protection.test", "id", "account_protection"),
					resource.TestCheckResourceAttr("synology_security_account_protection.test", "untrusted_attempts", "50"),
					resource.TestCheckResourceAttr("synology_security_account_protection.test", "untrusted_within_minutes", "1"),
					resource.TestCheckResourceAttr("synology_security_account_protection.test", "untrusted_lock_minutes", "30"),
					resource.TestCheckResourceAttr("synology_security_account_protection.test", "trusted_attempts", "10"),
					dsmHas(f, smartBlockAPI, "untrust_try", 50),
					sent(f, smartBlockAPI+".set", "[enabled untrust_try]"),
				),
			},
			{
				Config: config(f, "synology_security_account_protection",
					"  enabled = true\n  untrusted_attempts = 50\n  trusted_lock_minutes = 0\n  trusted_within_minutes = 9\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmHas(f, smartBlockAPI, "trust_lock", 0),
					dsmHas(f, smartBlockAPI, "trust_minute", 9),
					sent(f, smartBlockAPI+".set", "[trust_lock trust_minute]"),
					calls(f, smartBlockAPI+".set", 2),
				),
			},
			{
				ResourceName:      "synology_security_account_protection.test",
				ImportState:       true,
				ImportStateId:     "account_protection",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_security_account_protection.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

func TestSecurityAccountProtectionRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      config(f, "synology_security_account_protection", "  untrusted_attempts = 1000\n"),
				ExpectError: regexp.MustCompile(`untrusted_attempts\s+must\s+be\s+between\s+1\s+and\s+999`),
			},
			{
				Config:      config(f, "synology_security_account_protection", "  trusted_within_minutes = 0\n"),
				ExpectError: regexp.MustCompile(`trusted_within_minutes\s+must\s+be\s+between\s+1\s+and\s+999`),
			},
		},
	})
}

// A lost reply to a write that took effect is read back with a warning.
func TestSecurityAccountProtectionLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce(smartBlockAPI+".set", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "synology_security_account_protection", "  untrusted_attempts = 40\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				dsmHas(f, smartBlockAPI, "untrust_try", 40),
				calls(f, smartBlockAPI+".set", 1),
			),
		}},
	})
}

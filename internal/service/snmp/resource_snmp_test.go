package snmp_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const api = "SYNO.Core.SNMP"

func snmpConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "resource \"synology_snmp\" \"test\" {\n"+body+"}\n")
}

func dsmHas(f *dsmfake.Fake, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.SecuritySetting(api, key); fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func sets(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(api + ".set"); got != want {
			return fmt.Errorf("%d set calls, want %d", got, want)
		}

		return nil
	}
}

func sent(f *dsmfake.Fake, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := fmt.Sprint(f.LastKeys(api + ".set")); got != want {
			return fmt.Errorf("the last set sent %s, want %s", got, want)
		}

		return nil
	}
}

func password(f *dsmfake.Fake, privacy bool, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if !f.SNMPPassword(privacy, want) {
			return fmt.Errorf("DSM does not hold the expected password (privacy %v)", privacy)
		}

		return nil
	}
}

const v3 = `  enabled                     = true
  v3_enabled                  = true
  v3_username                 = "monitor"
  v3_auth_protocol            = "SHA"
  v3_auth_password_wo         = "first-pass-1"
  v3_auth_password_wo_version = 1
`

func TestSNMPLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves DSM as it is.
		CheckDestroy: dsmHas(f, "enable_snmp", true),
		Steps: []resource.TestStep{
			{
				// Turning SNMPv3 on sends the user, protocol and password.
				Config: snmpConfig(f, v3+"  location = \"rack 1\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "id", "snmp"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_username", "monitor"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_auth_protocol", "SHA"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v1v2c_enabled", "false"),
					resource.TestCheckResourceAttr("synology_snmp.test", "location", "rack 1"),
					resource.TestCheckResourceAttr("synology_snmp.test", "contact", ""),
					resource.TestCheckNoResourceAttr("synology_snmp.test", "v3_auth_password_wo"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_auth_password_wo_version", "1"),
					dsmHas(f, "rouser", "monitor"),
					password(f, false, "first-pass-1"),
					sets(f, 1),
					sent(f, "[auth_type enable_snmp enable_snmp_v1v2 enable_snmp_v3 location password rouser]"),
				),
			},
			{
				// A change that needs no password sends none: DSM keeps it.
				Config: snmpConfig(f, v3+"  location = \"rack 1\"\n  contact = \"ops\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "contact", "ops"),
					password(f, false, "first-pass-1"),
					sets(f, 2),
					sent(f, "[auth_type contact enable_snmp enable_snmp_v1v2 enable_snmp_v3 location rouser]"),
				),
			},
			{
				// A change in DSM to an unmanaged setting plans nothing.
				PreConfig: func() { f.SetSecuritySetting(api, "name", "nas") },
				Config:    snmpConfig(f, v3+"  location = \"rack 1\"\n  contact = \"ops\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr("synology_snmp.test", "system_name", "nas"),
			},
			{
				// A new version sends the new password.
				Config: snmpConfig(f, `  enabled                     = true
  v3_enabled                  = true
  v3_auth_password_wo         = "second-pass-2"
  v3_auth_password_wo_version = 2
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					password(f, false, "second-pass-2"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_auth_password_wo_version", "2"),
					sets(f, 3),
				),
			},
			{
				ResourceName:            "synology_snmp.test",
				ImportState:             true,
				ImportStateId:           "snmp",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"v3_auth_password_wo_version"},
			},
			{
				// An import knows no secret's version; without one, the
				// import plans nothing.
				Config:          snmpConfig(f, "  enabled = true\n  v3_enabled = true\n"),
				ResourceName:    "synology_snmp.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  "synology_snmp.test",
				ImportState:   true,
				ImportStateId: "terminal",
				ExpectError:   regexp.MustCompile(`the\s+only\s+import\s+ID\s+is\s+"snmp"`),
			},
			{
				// Turning SNMP off keeps the SNMPv3 user.
				Config: snmpConfig(f, "  enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "enabled", "false"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_enabled", "false"),
					sent(f, "[enable_snmp enable_snmp_v1v2 enable_snmp_v3]"),
				),
			},
			{
				// Back on: a configured password is sent again.
				Config: snmpConfig(f, v3),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "enabled", "true"),
					password(f, false, "first-pass-1"),
				),
			},
		},
	})
}

// A setting configured without its switch is written while DSM has the switch
// on.
func TestSNMPSwitchOnInDSM(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: snmpConfig(f, v3)},
			{
				Config: snmpConfig(f, "  v3_username = \"other\"\n  location = \"rack 1\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_enabled", "true"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_username", "other"),
					dsmHas(f, "rouser", "other"),
					dsmHas(f, "location", "rack 1"),
					sent(f, "[enable_snmp enable_snmp_v1v2 enable_snmp_v3 location rouser]"),
				),
			},
		},
	})
}

// The first time SNMPv3 turns on, DSM starts to show its protocol and privacy
// switch, which the state of a DSM without SNMPv3 holds as null.
func TestSNMPFirstV3InUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: snmpConfig(f, "  enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("synology_snmp.test", "v3_auth_protocol"),
					resource.TestCheckNoResourceAttr("synology_snmp.test", "v3_privacy_enabled"),
				),
			},
			{
				Config: snmpConfig(f, v3),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_auth_protocol", "SHA"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_privacy_enabled", "false"),
				),
			},
		},
	})
}

// SNMPv3 turns on again without a password while DSM holds the user: DSM kept
// the password with it.
func TestSNMPTurnsOnWithKeptPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: snmpConfig(f, v3)},
			{Config: snmpConfig(f, "  enabled = false\n")},
			{
				Config: snmpConfig(f, "  enabled = true\n  v3_enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_enabled", "true"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_username", "monitor"),
					password(f, false, "first-pass-1"),
					sent(f, "[auth_type enable_snmp enable_snmp_v1v2 enable_snmp_v3 rouser]"),
				),
			},
		},
	})
}

// A refused create saves nothing, so the next apply creates the resource and
// replaces nothing.
func TestSNMPRefusedCreate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      snmpConfig(f, "  enabled = true\n  v3_enabled = true\n  v3_username = \"monitor\"\n"),
				ExpectError: regexp.MustCompile(`turning\s+SNMPv3\s+on\s+needs\s+its\s+password`),
			},
			{
				Config: snmpConfig(f, v3),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_snmp.test", plancheck.ResourceActionCreate),
				}},
				Check: sets(f, 1),
			},
		},
	})
}

func TestSNMPCommunityAndPrivacy(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: snmpConfig(f, v3+`  v1v2c_enabled                  = true
  community_wo                   = "public-ish"
  community_wo_version           = 1
  v3_privacy_enabled             = true
  v3_privacy_protocol            = "AES"
  v3_privacy_password_wo         = "privacy-pass-1"
  v3_privacy_password_wo_version = 1
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmHas(f, "rocommunity", "public-ish"),
					dsmHas(f, "privacy_type", "AES"),
					password(f, true, "privacy-pass-1"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_privacy_enabled", "true"),
					resource.TestCheckNoResourceAttr("synology_snmp.test", "community_wo"),
					resource.TestCheckNoResourceAttr("synology_snmp.test", "v3_privacy_password_wo"),
				),
			},
			{
				// The community is not state: a change in DSM shows nothing,
				// and is not overwritten until the version changes.
				PreConfig: func() { f.SetSecuritySetting(api, "rocommunity", "changed-in-dsm") },
				Config: snmpConfig(f, v3+`  v1v2c_enabled                  = true
  community_wo                   = "public-ish"
  community_wo_version           = 1
  v3_privacy_enabled             = true
  v3_privacy_protocol            = "AES"
  v3_privacy_password_wo         = "privacy-pass-1"
  v3_privacy_password_wo_version = 1
`),
				PlanOnly: true,
			},
		},
	})
}

func TestSNMPRefusals(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		body string
		want string
	}{
		"no protocol":             {"  enabled = true\n  v1v2c_enabled = false\n  v3_enabled = false\n", `SNMP\s+needs\s+a\s+protocol`},
		"location while off":      {"  enabled = false\n  location = \"x\"\n", `location\s+needs\s+enabled\s+=\s+true`},
		"user, v3 configured off": {"  v3_enabled = false\n  v3_username = \"x\"\n", `v3_username\s+needs\s+v3_enabled\s+=\s+true`},
		"user, v3 off in DSM":     {"  v3_username = \"x\"\n", `without\s+it\s+the\s+switch\s+is\s+off`},
		"password no version":     {"  enabled = true\n  v3_enabled = true\n  v3_auth_password_wo = \"long-enough\"\n", `Missing\s+v3_auth_password_wo_version`},
		"version no password":     {"  enabled = true\n  v3_enabled = true\n  v3_auth_password_wo_version = 1\n", `without\s+v3_auth_password_wo`},
		"short password":          {"  enabled = true\n  v3_enabled = true\n  v3_auth_password_wo = \"short\"\n  v3_auth_password_wo_version = 1\n", `at\s+least\s+8`},
		"bad protocol":            {"  enabled = true\n  v3_enabled = true\n  v3_auth_protocol = \"SHA512\"\n", `v3_auth_protocol must be one of "MD5", "SHA"; got "SHA512"`},
		"bad charset":             {"  enabled = true\n  v1v2c_enabled = true\n  community_wo = \"has space\"\n  community_wo_version = 1\n", `Invalid\s+community_wo`},
		"v3 without password":     {"  enabled = true\n  v3_enabled = true\n  v3_username = \"monitor\"\n", `turning\s+SNMPv3\s+on\s+needs\s+its\s+password`},
		"v1v2c without community": {"  enabled = true\n  v1v2c_enabled = true\n", `DSM\s+holds\s+no\s+SNMP\s+community`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: snmpConfig(f, tc.body), ExpectError: regexp.MustCompile(tc.want)}},
			})

			if n := f.Calls(api + ".set"); n != 0 {
				t.Errorf("%d set calls; a refused configuration writes nothing", n)
			}
		})
	}
}

// DSM refuses: the error is shown, read once, and the version stays out of
// state, so the next apply sends the password again.
func TestSNMPWriteRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce(api+".set", 2202)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: snmpConfig(f, v3), ExpectError: regexp.MustCompile(`SNMP\s+settings\s+do\s+not\s+go\s+together`)},
			{
				Config: snmpConfig(f, v3),
				Check:  resource.ComposeAggregateTestCheckFunc(password(f, false, "first-pass-1"), sets(f, 2)),
			},
		},
	})
}

// A lost reply to a write that took effect is read back, never resent within
// the apply. DSM never shows the password the write carried, so its version
// is not saved, and the next apply sends it again.
func TestSNMPLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce(api+".set", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: snmpConfig(f, v3), ExpectError: regexp.MustCompile(`SNMP\s+secret\s+not\s+confirmed`)},
			{
				PreConfig: func() {
					if f.Calls(api+".set") != 1 {
						t.Errorf("the write was sent %d times within the apply", f.Calls(api+".set"))
					}
				},
				Config: snmpConfig(f, v3),
				Check: resource.ComposeAggregateTestCheckFunc(dsmHas(f, "enable_snmp_v3", true), sets(f, 2), password(f, false, "first-pass-1"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_auth_password_wo_version", "1")),
			},
		},
	})
}

// A write that carries only a new secret cannot be confirmed by reading DSM
// back, so one DSM refused (2202) or answered busy (117) does not save the
// new version, and the next apply sends the secret again. A refused one is
// reported as the write's error, never as a change that took effect.
func TestSNMPSecretVersionNeedsAnAnsweredWrite(t *testing.T) {
	t.Parallel()

	second := strings.NewReplacer(`"first-pass-1"`, `"second-pass-2"`, "password_wo_version = 1", "password_wo_version = 2").Replace(v3)

	for code, want := range map[int]string{
		2202: `(?s)Writing\s+DSM\s+SNMP\s+settings.*SNMP\s+secret\s+not\s+changed|SNMP\s+secret\s+not\s+changed.*Writing\s+DSM\s+SNMP\s+settings`,
		117:  `SNMP\s+secret\s+not\s+confirmed`,
	} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: snmpConfig(f, v3)},
					{
						PreConfig:   func() { f.FailOnce(api+".set", code) },
						Config:      snmpConfig(f, second),
						ExpectError: regexp.MustCompile(want),
					},
					{Config: snmpConfig(f, second), PlanOnly: true, ExpectNonEmptyPlan: true},
					{
						Config: snmpConfig(f, second),
						Check: resource.ComposeAggregateTestCheckFunc(password(f, false, "second-pass-2"),
							resource.TestCheckResourceAttr("synology_snmp.test", "v3_auth_password_wo_version", "2")),
					},
				},
			})
		})
	}
}

// A protocol configured on while SNMP is configured off is refused by
// validation, before any plan; one configured on while SNMP is off in DSM,
// with enabled unset, is refused by the apply before writing. Neither could
// ever show: DSM turns both protocols off with SNMP.
func TestSNMPProtocolNeedsSNMP(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body     string
		planOnly bool
		want     string
	}{
		"enabled false":        {"  enabled    = false\n  v3_enabled = true\n", true, `v3_enabled\s+needs\s+enabled\s+=\s+true`},
		"enabled false, v1v2c": {"  enabled       = false\n  v1v2c_enabled = true\n", true, `v1v2c_enabled\s+needs\s+enabled\s+=\s+true`},
		"enabled unset":        {strings.TrimPrefix(v3, "  enabled                     = true\n"), false, `SNMP\s+is\s+off\s+in\s+DSM`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      snmpConfig(f, tc.body),
					PlanOnly:    tc.planOnly,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			if n := f.Calls(api + ".set"); n != 0 {
				t.Errorf("%d set calls reached DSM", n)
			}
		})
	}
}

// With the write guard on, SNMP writes need settings writes allowed.
func TestSNMPWriteGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, "SYNOLOGY_ACC_WRITE_PREFIX", acctest.Prefix)),
		Steps: []resource.TestStep{{
			Config:      snmpConfig(f, v3),
			ExpectError: regexp.MustCompile(`settings\s+writes\s+are\s+not\s+allowed`),
		}},
	})

	if n := f.Calls(api + ".set"); n != 0 {
		t.Errorf("%d set calls reached DSM", n)
	}
}

// A switch that is unknown while planning and turns SNMP off in the apply
// takes the protocols with it.
func TestSNMPTurnedOffByUnknownSwitch(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(on bool) string {
		return snmpConfig(f, "  enabled = terraform_data.on.output\n") +
			fmt.Sprintf("\nresource \"terraform_data\" \"on\" {\n  input = %t\n}\n", on)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: snmpConfig(f, v3+"  v1v2c_enabled = true\n  community_wo = \"tfacc-ro\"\n  community_wo_version = 1\n")},
			{
				Config: config(true),
				Check:  resource.TestCheckResourceAttr("synology_snmp.test", "v3_enabled", "true"),
			},
			{
				Config: config(false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "enabled", "false"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v1v2c_enabled", "false"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_enabled", "false"),
				),
			},
		},
	})
}

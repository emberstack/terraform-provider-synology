package appportal_test

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const ruleAddr = "synology_appportal_reverse_proxy.test"

// ruleConfig is a rule on port 443 of host, to localhost:5000, with extra
// lines inside the resource.
func ruleConfig(f *dsmfake.Fake, description, host, extra string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "test" {
  description = %q
  source = {
    protocol = "https"
    hostname = %q
    port     = 443
  }
  destination = {
    protocol = "http"
    hostname = "localhost"
    port     = 5000
  }
%s
}
`, description, host, extra))
}

func rulesInDSM(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := len(f.ReverseProxyRules()); got != want {
			return fmt.Errorf("DSM has %d rules, want %d", got, want)
		}

		return nil
	}
}

func ruleInDSM(f *dsmfake.Fake, check func(rule map[string]any) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		rules := f.ReverseProxyRules()
		if len(rules) != 1 {
			return fmt.Errorf("DSM has %d rules, want 1", len(rules))
		}

		return check(rules[0])
	}
}

// otherRule is a rule made in DSM.
func otherRule(description, host string, port int) map[string]any {
	return map[string]any{
		"description":       description,
		"frontend":          map[string]any{"acl": nil, "fqdn": host, "port": port, "protocol": 1, "https": map[string]any{"hsts": false}},
		"backend":           map[string]any{"fqdn": "localhost", "port": 5000, "protocol": 0},
		"customize_headers": []any{}, "proxy_connect_timeout": 60, "proxy_read_timeout": 60, "proxy_send_timeout": 60,
		"proxy_http_version": 1, "proxy_intercept_errors": false,
	}
}

func TestReverseProxyLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	profile := `
resource "synology_appportal_access_control_profile" "test" {
  name = "tfacc-acl"
  rules = [
    { address = "192.0.2.0/24", allow = true },
    { allow = false },
  ]
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             rulesInDSM(f, 0),
		Steps: []resource.TestStep{
			{
				Config: ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", `
  hsts                      = true
  access_control_profile_id = synology_appportal_access_control_profile.test.id
  custom_headers = [
    { name = "Upgrade", value = "$http_upgrade" },
    { name = "Connection", value = "$connection_upgrade" },
  ]
`) + profile,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(ruleAddr, "id"),
					resource.TestCheckResourceAttr(ruleAddr, "source.hostname", "tfacc-rule.example.com"),
					resource.TestCheckResourceAttr(ruleAddr, "destination.port", "5000"),
					resource.TestCheckResourceAttr(ruleAddr, "custom_headers.#", "2"),
					resource.TestCheckResourceAttr(ruleAddr, "http_version", "1.1"),
					resource.TestCheckResourceAttr(ruleAddr, "connect_timeout", "60"),
					resource.TestCheckResourceAttr(ruleAddr, "use_destination_error_pages", "true"),
					resource.TestCheckResourceAttrPair(ruleAddr, "access_control_profile_id", "synology_appportal_access_control_profile.test", "id"),
					ruleInDSM(f, func(rule map[string]any) error {
						frontend := rule["frontend"].(map[string]any)
						if frontend["https"].(map[string]any)["hsts"] != true || frontend["acl"] == nil {
							return fmt.Errorf("DSM frontend = %v", frontend)
						}

						return nil
					}),
				),
			},
			{
				Config: ruleConfig(f, "tfacc-rule-2", "tfacc-rule.example.com", `
  connect_timeout             = 30
  read_timeout                = 600
  http_version                = "1.0"
  use_destination_error_pages = false
`) + profile,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ruleAddr, "description", "tfacc-rule-2"),
					resource.TestCheckResourceAttr(ruleAddr, "custom_headers.#", "0"),
					resource.TestCheckResourceAttr(ruleAddr, "hsts", "false"),
					resource.TestCheckNoResourceAttr(ruleAddr, "access_control_profile_id"),
					ruleInDSM(f, func(rule map[string]any) error {
						if rule["proxy_http_version"] != float64(0) || rule["proxy_intercept_errors"] != true || rule["proxy_read_timeout"] != float64(600) {
							return fmt.Errorf("DSM rule = %v", rule)
						}

						return nil
					}),
				),
			},
			{
				Config:   ruleConfig(f, "tfacc-rule-2", "tfacc-rule.example.com", "  connect_timeout = 30\n  read_timeout = 600\n  http_version = \"1.0\"\n  use_destination_error_pages = false\n") + profile,
				PlanOnly: true,
			},
			{
				ResourceName:      ruleAddr,
				ImportState:       true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) { return s.RootModule().Resources[ruleAddr].Primary.ID, nil },
				ImportStateVerify: true,
			},
			{
				ResourceName:    ruleAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:      "synology_appportal_access_control_profile.test",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return s.RootModule().Resources["synology_appportal_access_control_profile.test"].Primary.ID, nil
				},
			},
		},
	})
}

// A rule deleted in DSM is created again.
func TestReverseProxyRemovedOutside(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					for _, rule := range f.ReverseProxyRules() {
						f.RemoveReverseProxyRule(rule["UUID"].(string))
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionCreate)},
				},
				Check: rulesInDSM(f, 1),
			},
		},
	})
}

// The provider refuses a source another rule has before it creates the rule.
// Nothing is written.
func TestReverseProxyRefusals(t *testing.T) {
	t.Parallel()

	everyHost := `
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", port = 8443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
}
`

	cases := map[string]struct {
		seed   func(f *dsmfake.Fake)
		config func(f *dsmfake.Fake) string
		want   string
	}{
		"a taken source": {
			seed:   func(f *dsmfake.Fake) { f.SetReverseProxyRule(otherRule("tfacc-other", "tfacc-rule.example.com", 443)) },
			config: func(f *dsmfake.Fake) string { return ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "") },
			want:   `already answers tfacc-rule.example.com on port 443`,
		},
		"a second rule for every host": {
			seed: func(f *dsmfake.Fake) {
				rule := otherRule("tfacc-other", "", 8443)
				rule["frontend"].(map[string]any)["fqdn"] = nil
				f.SetReverseProxyRule(rule)
			},
			config: func(f *dsmfake.Fake) string { return acctest.FakeConfig(f, everyHost) },
			want:   `already answers every host on port 8443`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.seed != nil {
				tc.seed(f)
			}

			before := len(f.ReverseProxyRules())

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: tc.config(f), ExpectError: regexp.MustCompile(spaced(tc.want))}},
			})

			if got := len(f.ReverseProxyRules()); got != before || f.Calls("SYNO.Core.AppPortal.ReverseProxy.create") != 0 {
				t.Errorf("a refused rule was written to DSM: %d rules, %d creates", got, f.Calls("SYNO.Core.AppPortal.ReverseProxy.create"))
			}
		})
	}
}

// A rule may answer on the ports DSM serves itself on (5000 and 5001), known when
// the rule is planned or not, when it is created and when it is changed.
func TestReverseProxyOnDSMPorts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(port string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "port" {
  input = 5001
}

resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "tfacc-rule.example.com", port = %s }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`, port))
	}

	onPort := func(want int) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(ruleAddr, "source.port", fmt.Sprint(want)),
			ruleInDSM(f, func(rule map[string]any) error {
				if got := rule["frontend"].(map[string]any)["port"]; got != float64(want) {
					return fmt.Errorf("DSM's rule is on port %v, want %d", got, want)
				}

				return nil
			}),
		)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             rulesInDSM(f, 0),
		Steps: []resource.TestStep{
			{Config: config("terraform_data.port.output"), Check: onPort(5001)},
			{Config: config("5000"), Check: onPort(5000)},
		},
	})
}

// DSM stores HSTS for an HTTP source too, and state shows it.
func TestReverseProxyHSTSOnHTTPSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "http", hostname = "tfacc-rule.example.com", port = 15080 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
  hsts        = true
}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ruleAddr, "source.protocol", "http"),
				resource.TestCheckResourceAttr(ruleAddr, "hsts", "true"),
				ruleInDSM(f, func(rule map[string]any) error {
					frontend := rule["frontend"].(map[string]any)
					if frontend["protocol"] != float64(0) || frontend["https"].(map[string]any)["hsts"] != true {
						return fmt.Errorf("DSM frontend = %v, want HTTP with HSTS", frontend)
					}

					return nil
				}),
			),
		}},
	})
}

// DSM tells sources apart by case, so a rule whose host differs from another
// rule's only in case is created, and hosts read back as configured.
func TestReverseProxySourceInAnotherCase(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetReverseProxyRule(otherRule("tfacc-other", "tfacc-rule.example.com", 443))

	config := func(extra string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "TFACC-Rule.example.com", port = 443 }
  destination = { protocol = "http", hostname = "Backend.example.com", port = 5000 }
%s}
`, extra))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             rulesInDSM(f, 1),
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ruleAddr, "source.hostname", "TFACC-Rule.example.com"),
					resource.TestCheckResourceAttr(ruleAddr, "destination.hostname", "Backend.example.com"),
					rulesInDSM(f, 2),
				),
			},
			{
				Config: config("  read_timeout = 90\n"),
				Check:  resource.TestCheckResourceAttr(ruleAddr, "read_timeout", "90"),
			},
		},
	})
}

// DSM does not keep descriptions unique: two rules of one apply may share
// one, when they are created and when they are changed.
func TestReverseProxySharedDescription(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(description string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "a" {
  description = %[1]q
  source      = { protocol = "https", hostname = "tfacc-a.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}

resource "synology_appportal_reverse_proxy" "b" {
  description = %[1]q
  source      = { protocol = "https", hostname = "tfacc-b.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`, description))
	}

	described := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			rules := f.ReverseProxyRules()
			if len(rules) != 2 || rules[0]["description"] != want || rules[1]["description"] != want {
				return fmt.Errorf("DSM rules = %v, want two described %s", rules, want)
			}

			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             rulesInDSM(f, 0),
		Steps: []resource.TestStep{
			{Config: config("tfacc-same"), Check: described("tfacc-same")},
			{Config: config("tfacc-same-2"), Check: described("tfacc-same-2")},
		},
	})
}

// DSM stores a rule with the id of a profile it does not have, and state
// shows it.
func TestReverseProxyUnknownProfile(t *testing.T) {
	t.Parallel()

	const id = "00000000-0000-0000-0000-000000000000"

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", fmt.Sprintf("  access_control_profile_id = %q", id)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ruleAddr, "access_control_profile_id", id),
				ruleInDSM(f, func(rule map[string]any) error {
					if got := rule["frontend"].(map[string]any)["acl"]; got != id {
						return fmt.Errorf("DSM's rule has profile %v, want %s", got, id)
					}

					return nil
				}),
			),
		}},
	})
}

// A rule for every host has a null source host in the configuration, in DSM
// and in state, also after an import.
func TestReverseProxyEveryHostLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(extra string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", port = 8443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
%s}
`, extra))
	}

	everyHost := ruleInDSM(f, func(rule map[string]any) error {
		if got, sent := rule["frontend"].(map[string]any)["fqdn"]; !sent || got != nil {
			return fmt.Errorf("DSM's source host = %v (sent: %t), want null", got, sent)
		}

		return nil
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             rulesInDSM(f, 0),
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(ruleAddr, "source.hostname"),
					resource.TestCheckResourceAttr(ruleAddr, "source.port", "8443"),
					everyHost,
				),
			},
			{
				ResourceName:      ruleAddr,
				ImportState:       true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) { return s.RootModule().Resources[ruleAddr].Primary.ID, nil },
				ImportStateVerify: true,
			},
			{
				Config: config("  read_timeout = 90\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ruleAddr, "read_timeout", "90"),
					everyHost,
				),
			},
		},
	})
}

// A rule deleted in DSM after the plan was made (here a plan made with
// -refresh=false) is reported, not created again.
func TestReverseProxyMissingOnUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "")},
			{
				PreConfig: func() {
					for _, rule := range f.ReverseProxyRules() {
						f.RemoveReverseProxyRule(rule["UUID"].(string))
					}
				},
				Config:      ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "  read_timeout = 90\n"),
				ExpectError: regexp.MustCompile(spaced(`Reverse proxy rule is missing on DSM`)),
			},
		},
	})

	if n := f.Calls("SYNO.Core.AppPortal.ReverseProxy.update"); n != 0 {
		t.Errorf("%d updates of a rule DSM no longer lists", n)
	}
}

func TestReverseProxyValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		config string
		want   string
	}{
		"any host on 443": {`
  description = "tfacc-rule"
  source      = { protocol = "https", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
`, `DSM keeps ports 80 and 443 for rules with a host name`},
		"duplicate headers": {`
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "tfacc.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
  custom_headers = [{ name = "X-A", value = "1" }, { name = "x-a", value = "2" }]
`, `is set twice`},
		"timeout out of range": {`
  description     = "tfacc-rule"
  source          = { protocol = "https", hostname = "tfacc.example.com", port = 443 }
  destination     = { protocol = "http", hostname = "localhost", port = 5000 }
  connect_timeout = 0
`, `must be between 1 and 86400`},
		"unknown protocol": {`
  description = "tfacc-rule"
  source      = { protocol = "ftp", hostname = "tfacc.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
`, `must be one of "http", "https"`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      acctest.FakeConfig(f, "resource \"synology_appportal_reverse_proxy\" \"test\" {\n"+tc.config+"}\n"),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(spaced(tc.want)),
				}},
			})
		})
	}
}

// A create DSM acknowledges and never applies fails; one whose reply is lost
// is found by its source, saved as tainted, and never sent again.
func TestReverseProxyCreateFailures(t *testing.T) {
	t.Parallel()

	t.Run("ignored", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.IgnoreOnce("SYNO.Core.AppPortal.ReverseProxy.create")

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", ""),
				ExpectError: regexp.MustCompile(spaced(`the reverse proxy rule did not appear`)),
			}},
		})
	})

	t.Run("lost reply", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.FailAfterOnce("SYNO.Core.AppPortal.ReverseProxy.create", 100)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", ""),
				ExpectError: regexp.MustCompile(spaced(`created, but the reply was lost`)),
			}},
		})

		if n := f.Calls("SYNO.Core.AppPortal.ReverseProxy.create"); n != 1 {
			t.Errorf("%d creates; a write is never sent twice", n)
		}
	})

	t.Run("refused", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.FailOnce("SYNO.Core.AppPortal.ReverseProxy.create", 4154)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", ""),
				ExpectError: regexp.MustCompile(spaced(`appeared in DSM while this one was being created`)),
			}},
		})
	})
}

// Two rules of one apply with the same source and description: neither takes the
// other for its own, also when the reply of a create is lost. One is created; the
// other is refused before DSM sees it, so a lost reply that waits for a second
// create is never met.
func TestReverseProxyTwinsNeverAdopt(t *testing.T) {
	t.Parallel()

	const create = "SYNO.Core.AppPortal.ReverseProxy.create"

	twin := func(name string) string {
		return fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" %q {
  description = "tfacc-twin"
  source      = { protocol = "https", hostname = "tfacc-twin.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`, name)
	}

	for name, loseSecond := range map[string]bool{"the first reply is lost": false, "a second reply would be lost": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			if !loseSecond {
				f.FailAfterOnce(create, 100)
			}

			// The first create takes long enough for the other rule to check its
			// source meanwhile, if it were let.
			f.BeforeReverseProxyCreate(func() {
				time.Sleep(500 * time.Millisecond)

				if loseSecond {
					f.FailAfterOnce(create, 100)
				}
			})

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy:             rulesInDSM(f, 0),
				Steps: []resource.TestStep{
					{
						Config:      acctest.FakeConfig(f, twin("a")+twin("b")),
						ExpectError: regexp.MustCompile(spaced(`already answers tfacc-twin.example.com on port 443`)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							rulesInDSM(f, 1),
							func(s *terraform.State) error {
								a := s.RootModule().Resources["synology_appportal_reverse_proxy.a"]
								b := s.RootModule().Resources["synology_appportal_reverse_proxy.b"]

								if (a == nil) == (b == nil) {
									return fmt.Errorf("state holds a: %t, b: %t; want exactly one", a != nil, b != nil)
								}

								return nil
							},
						),
					},
				},
			})

			if n := f.Calls(create); n != 1 {
				t.Errorf("%d creates reached DSM, want 1: a source is checked and taken in one go", n)
			}
		})
	}
}

// An update DSM acknowledges but never applies fails after the read-back.
func TestReverseProxyUpdateIgnored(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "")},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.AppPortal.ReverseProxy.update") },
				Config:      ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "  read_timeout = 90\n"),
				ExpectError: regexp.MustCompile(spaced(`DSM accepted the change, but did not show it`)),
			},
		},
	})
}

// spaced lets a message match across the line breaks Terraform wraps
// diagnostics at.
func spaced(s string) string {
	return strings.ReplaceAll(regexp.QuoteMeta(s), " ", `\s+`)
}

// A rule may answer on the address the provider's endpoint names, for that
// host or for every host: DSM may well be published through such a rule.
func TestReverseProxyOnProviderEndpoint(t *testing.T) {
	t.Parallel()

	for name, named := range map[string]bool{"same host": true, "every host": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			u, err := url.Parse(f.URL())
			if err != nil {
				t.Fatal(err)
			}

			hostname := ""
			if named {
				hostname = fmt.Sprintf("hostname = %q,", u.Hostname())
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy:             rulesInDSM(f, 0),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-endpoint"
  source      = { protocol = "https", %s port = %s }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`, hostname, u.Port())),
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr(ruleAddr, "source.port", u.Port()),
						rulesInDSM(f, 1),
					),
				}},
			})
		})
	}
}

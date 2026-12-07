package appportal_test

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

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

// The provider refuses sources that would take DSM's own requests and
// profiles DSM does not list at plan time, and sources and descriptions other
// rules have when it creates the rule: nothing is written.
func TestReverseProxyPlanRefusals(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		seed   func(f *dsmfake.Fake)
		config func(f *dsmfake.Fake) string
		want   string
	}{
		"DSM's HTTPS port": {
			config: func(f *dsmfake.Fake) string {
				return acctest.FakeConfig(f, `
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "tfacc-rule.example.com", port = 5001 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`)
			},
			want: `Port 5001 is one DSM serves its own web interface`,
		},
		"DSM's domain": {
			seed:   func(f *dsmfake.Fake) { f.SetDSMWeb(5000, 5001, "tfacc-nas.example.com") },
			config: func(f *dsmfake.Fake) string { return ruleConfig(f, "tfacc-rule", "tfacc-nas.example.com", "") },
			want:   `DSM serves itself on the domain`,
		},
		"a taken description": {
			seed:   func(f *dsmfake.Fake) { f.SetReverseProxyRule(otherRule("tfacc-rule", "tfacc-other.example.com", 443)) },
			config: func(f *dsmfake.Fake) string { return ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "") },
			want:   `already has a reverse proxy rule described "tfacc-rule"`,
		},
		"a taken source in other case": {
			seed:   func(f *dsmfake.Fake) { f.SetReverseProxyRule(otherRule("tfacc-other", "TFACC-rule.example.com", 443)) },
			config: func(f *dsmfake.Fake) string { return ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", "") },
			want:   `already answers TFACC-rule.example.com on port 443`,
		},
		"an unknown profile": {
			config: func(f *dsmfake.Fake) string {
				return ruleConfig(f, "tfacc-rule", "tfacc-rule.example.com", `  access_control_profile_id = "00000000-0000-0000-0000-000000000000"`)
			},
			want: `lists no access control profile`,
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
				t.Errorf("a refused plan wrote to DSM: %d rules, %d creates", got, f.Calls("SYNO.Core.AppPortal.ReverseProxy.create"))
			}
		})
	}
}

func TestReverseProxyValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		config string
		want   string
	}{
		"upper case host": {`
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "TFACC.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
`, `must be in lower case`},
		"any host on 443": {`
  description = "tfacc-rule"
  source      = { protocol = "https", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
`, `DSM keeps ports 80 and 443 for rules with a host name`},
		"HSTS over HTTP": {`
  description = "tfacc-rule"
  source      = { protocol = "http", hostname = "tfacc.example.com", port = 80 }
  destination = { protocol = "http", hostname = "localhost", port = 5000 }
  hsts        = true
`, `Set hsts only with source.protocol = "https"`},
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
`, `must be one of http, https`},
		"forwarding to itself": {`
  description = "tfacc-rule"
  source      = { protocol = "https", hostname = "tfacc.example.com", port = 8443 }
  destination = { protocol = "http", hostname = "tfacc.example.com", port = 8443 }
`, `cannot forward requests to its own source`},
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

// A rule whose source is the provider's own endpoint, host and port, could
// take the requests the provider sends to DSM: it is refused at plan time.
// The host is compared without case, and a source for every host on the
// endpoint's port is refused too.
func TestReverseProxyRuleOnProviderEndpointIsRefused(t *testing.T) {
	t.Parallel()

	for name, host := range map[string]string{"same host": "%s", "every host": "", "host in another case": "localhost"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			u, err := url.Parse(f.URL())
			if err != nil {
				t.Fatal(err)
			}

			hostname := ""
			if host != "" {
				hostname = fmt.Sprintf("hostname = %q,", strings.ReplaceAll(host, "%s", u.Hostname()))
			}

			config := acctest.FakeConfig(f, "")
			if name == "host in another case" {
				// The provider signs in through a host name in upper case.
				config = strings.Replace(config, u.Hostname(), "LOCALHOST", 1)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: config + fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "test" {
  description = "tfacc-endpoint"
  source      = { protocol = "https", %s port = %s }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`, hostname, u.Port()),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(`(?s)Source would take DSM's own requests.*provider's endpoint`),
				}},
			})

			if n := f.Calls("SYNO.Core.AppPortal.ReverseProxy.create"); n != 0 {
				t.Errorf("a rule on the provider's own endpoint %s was created (%d creates)", u.Host, n)
			}
		})
	}
}

// Two rules with one description in one apply: the description check and the
// create are serialised, so one of them is refused.
func TestReverseProxySameDescriptionInOneApply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_appportal_reverse_proxy" "a" {
  description = "tfacc-same"
  source      = { protocol = "https", hostname = "tfacc-a.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}

resource "synology_appportal_reverse_proxy" "b" {
  description = "tfacc-same"
  source      = { protocol = "https", hostname = "tfacc-b.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`),
			ExpectError: regexp.MustCompile(`Reverse proxy rule already exists`),
		}},
	})

	// The rule that was created is destroyed at the end of the test.
	if n := f.Calls("SYNO.Core.AppPortal.ReverseProxy.create"); n != 1 {
		t.Errorf("%d rules described tfacc-same were created; the provider keeps descriptions unique", n)
	}
}

// Two rules renamed to one description in one apply: each plan sees only the
// other's old description, so the apply must check and write one at a time.
func TestReverseProxySameDescriptionByUpdatesInOneApply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	rules := func(a, b string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_appportal_reverse_proxy" "a" {
  description = %q
  source      = { protocol = "https", hostname = "tfacc-a.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}

resource "synology_appportal_reverse_proxy" "b" {
  description = %q
  source      = { protocol = "https", hostname = "tfacc-b.example.com", port = 443 }
  destination = { protocol = "http", hostname = "localhost", port = 8080 }
}
`, a, b))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: rules("tfacc-a", "tfacc-b")},
			{
				Config:      rules("tfacc-same", "tfacc-same"),
				ExpectError: regexp.MustCompile(`Reverse proxy rule already exists`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.AppPortal.ReverseProxy.update"); n != 1 {
		t.Errorf("%d updates were sent; the provider keeps descriptions unique, so only the first rename may be written", n)
	}
}

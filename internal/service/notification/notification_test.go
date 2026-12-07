package notification_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	mailAPI      = "SYNO.Core.Notification.Mail.Conf"
	webhookAPI   = "SYNO.Core.Notification.Push.Webhook.Provider"
	templateAPI  = "SYNO.Core.Notification.Advance.FilterSettings.Template"
	variablesAPI = "SYNO.Core.Notification.Advance.Variables"
)

func holds(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(api)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

func check(cond func() bool, format string, args ...any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if !cond() {
			return fmt.Errorf(format, args...)
		}

		return nil
	}
}

func mailConfig(f *dsmfake.Fake, user, password string, version int, prefix string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_mail" "test" {
  enabled                  = true
  smtp_server              = "192.0.2.25"
  smtp_port                = 2525
  smtp_auth_enabled        = true
  smtp_username            = %q
  smtp_password_wo         = %q
  smtp_password_wo_version = %d
  sender_email             = "sender@example.com"
  subject_prefix           = %q
}
`, user, password, version, prefix))
}

func TestNotificationMail(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	authSent := func() bool { return slices.Contains(f.LastKeys(mailAPI+".set"), "smtp_auth") }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: mailConfig(f, "mailer", "first-pass", 1, "[NAS]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_server", "192.0.2.25"),
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_password_wo_version", "1"),
					resource.TestCheckNoResourceAttr("synology_notification_mail.test", "smtp_password_wo"),
					resource.TestCheckResourceAttr("synology_notification_mail.test", "send_welcome_mail", "false"),
					check(func() bool { return f.MailPassword("first-pass") }, "DSM does not hold the password sent"),
				),
			},
			{
				// A change elsewhere sends the whole form, but not the
				// password or the authentication.
				Config: mailConfig(f, "mailer", "first-pass", 1, "[NAS2]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, mailAPI, "subject_prefix", "[NAS2]"),
					check(func() bool { return !authSent() }, "smtp_auth was sent without a change to it"),
					check(func() bool { return f.MailPassword("first-pass") }, "DSM lost the password"),
				),
			},
			{
				// A new version sends the password again.
				Config: mailConfig(f, "mailer", "second-pass", 2, "[NAS2]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					check(authSent, "smtp_auth was not sent with a new version"),
					check(func() bool { return f.MailPassword("second-pass") }, "DSM does not hold the new password"),
				),
			},
			{
				ResourceName: "synology_notification_mail.test", ImportState: true, ImportStateId: "notification_mail",
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"smtp_password_wo_version"},
			},
		},
	})
}

// A refused write keeps the prior version, so the next apply sends the
// password again.
func TestNotificationMailPasswordRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: mailConfig(f, "mailer", "first-pass", 1, "[NAS]")},
			{
				PreConfig:   func() { f.FailOnce(mailAPI+".set", 4600) },
				Config:      mailConfig(f, "mailer", "second-pass", 2, "[NAS]"),
				ExpectError: regexp.MustCompile(`A write-only setting may not have changed`),
			},
			{
				Config: mailConfig(f, "mailer", "second-pass", 2, "[NAS]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_password_wo_version", "2"),
					check(func() bool { return f.MailPassword("second-pass") }, "the password was not sent again"),
				),
			},
		},
	})
}

func TestNotificationMailRefusals(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		body, want string
		oauth      bool
	}{
		"oauth":    {`enabled = true`, `DSM signs in to the mail server with OAuth`, true},
		"disabled": {`smtp_port = 465`, `stores the SMTP port only while mail is enabled`, false},
		"version":  {`smtp_password_wo = "x"`, `Set smtp_password_wo and smtp_password_wo_version together`, false},
		"port":     {`smtp_port = 0`, `smtp_port must be from 1 to 65535`, false},
		"sender":   {`sender_email = "not an address"`, `sender_email must be an e-mail address`, false},
		"no guard": {`smtp_server = "smtp.example.com"`, `is\s+not\s+inside\s+a\s+documentation\s+range`, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.oauth {
				f.ChangeSetting(mailAPI, "enable_oauth", true)
			}

			factories := acctest.FakeFactories(f)
			if name == "no guard" {
				factories = acctest.Factories(acctest.FakeEnv(f, "SYNOLOGY_ACC_WRITE_PREFIX", acctest.Prefix, "SYNOLOGY_ACC_WRITE_SETTINGS", "1"))
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{{
					Config:      acctest.FakeConfig(f, "resource \"synology_notification_mail\" \"test\" {\n  "+tc.body+"\n}\n"),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			if n := f.Calls(mailAPI + ".set"); n != 0 {
				t.Errorf("%d set calls; a refused configuration writes nothing", n)
			}
		})
	}
}

func webhookConfig(f *dsmfake.Fake, name, url, prefix string, version int) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_webhook" "test" {
  name             = %q
  url_wo           = %q
  url_wo_version   = %d
  headers_wo       = { Authorization = "Bearer secret-token" }
  body             = jsonencode({ text = "@@TEXT@@" })
  rule_template_id = 3
  prefix           = %q
}
`, name, url, version, prefix))
}

func TestNotificationWebhook(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	url := "https://hooks.example.invalid/x?token=abc"
	stored := func(key, want string) resource.TestCheckFunc {
		return check(func() bool { return fmt.Sprint(f.WebhookConfig("ops")[key]) == want }, "DSM's webhook %s is not %q", key, want)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: webhookConfig(f, "ops", url, "[NAS]", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "id", "1"),
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "type", "custom"),
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "method", "post"),
					resource.TestCheckNoResourceAttr("synology_notification_webhook.test", "url_wo"),
					resource.TestCheckNoResourceAttr("synology_notification_webhook.test", "headers_wo.%"),
					stored("url", url),
					stored("needssl", "true"),
					stored("req_header", "Content-Type:application/json\rAuthorization:Bearer secret-token\r"),
					stored("req_param", `{"text":"@@TEXT@@"}`),
				),
			},
			{
				Config: webhookConfig(f, "ops", url, "[NAS2]", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "prefix", "[NAS2]"),
					stored("url", url),
				),
			},
			{
				// A new URL with a new version.
				Config: webhookConfig(f, "ops", "http://hooks.example.invalid/y", "[NAS2]", 2),
				Check:  resource.ComposeAggregateTestCheckFunc(stored("url", "http://hooks.example.invalid/y"), stored("needssl", "false")),
			},
			{
				ResourceName: "synology_notification_webhook.test", ImportState: true, ImportStateId: "1",
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"url_wo_version", "body"},
			},
			{
				// Deleted in DSM: created again.
				PreConfig: func() { f.RemoveWebhook("ops") },
				Config:    webhookConfig(f, "ops", url, "[NAS2]", 2),
				Check:     resource.TestCheckResourceAttr("synology_notification_webhook.test", "id", "2"),
			},
		},
	})

	if f.WebhookConfig("ops") != nil {
		t.Errorf("the webhook is still there after destroy")
	}
}

func TestNotificationWebhookRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	// A webhook of that name in DSM is never adopted.
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: webhookConfig(f, "ops", "https://a.example.invalid/", "", 1)},
			{
				Config: webhookConfig(f, "ops", "https://a.example.invalid/", "", 1) + `
resource "synology_notification_webhook" "twin" {
  name   = "ops"
  url_wo = "https://b.example.invalid/"
}
`,
				ExpectError: regexp.MustCompile(`DSM already has a webhook named "ops"`),
			},
		},
	})

	for body, want := range map[string]string{
		`url_wo = "ftp://x.example.invalid/"`:                                       `url_wo must be an http or https URL`,
		`url_wo = "https://x.example.invalid/"` + "\n" + `method = "put"`:           `method must be one of`,
		`url_wo = "https://x.example.invalid/"` + "\n" + `headers_wo = {"a:b"="c"}`: `A header name must not`,
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config:      acctest.FakeConfig(f, "resource \"synology_notification_webhook\" \"bad\" {\n  name = \"bad\"\n"+body+"\n}\n"),
				ExpectError: regexp.MustCompile(want),
			}},
		})
	}
}

// A refused create saves nothing and is not sent again.
func TestNotificationWebhookCreateRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce(webhookAPI+".create", 120)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      webhookConfig(f, "ops", "https://a.example.invalid/?token=very-secret", "", 1),
			ExpectError: regexp.MustCompile(`Creating DSM notification webhook`),
		}},
	})

	if n := f.Calls(webhookAPI + ".create"); n != 1 || f.WebhookConfig("ops") != nil {
		t.Errorf("%d create calls, webhook %v; want one refused create", n, f.WebhookConfig("ops"))
	}
}

func templateConfig(f *dsmfake.Fake, name string, events ...string) string {
	return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_notification_rule_template\" \"test\" {\n  name           = %q\n  enabled_events = [%s]\n}\n",
		name, `"`+strings.Join(events, `", "`)+`"`))
}

func TestNotificationRuleTemplate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "id", "4"),
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "2"),
				),
			},
			{
				Config: templateConfig(f, "storage", "DiskFull"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_rule_template.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "name", "storage"),
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "1"),
				),
			},
			{ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateId: "4", ImportStateVerify: true},
			{ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateId: "all",
				ExpectError: regexp.MustCompile(`Import a rule template by its id`),
			},
			{
				Config:      templateConfig(f, "storage", "DiskFull", "NoSuchEvent"),
				ExpectError: regexp.MustCompile(`DSM knows no event NoSuchEvent`),
			},
			{
				PreConfig: func() { f.RemoveTemplate("storage") },
				Config:    templateConfig(f, "storage", "DiskFull"),
				Check:     resource.TestCheckResourceAttr("synology_notification_rule_template.test", "id", "5"),
			},
		},
	})
}

func TestNotificationRuleTemplateRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "Critical", "DiskFull"), ExpectError: regexp.MustCompile(`DSM already has a rule template named "Critical"`)},
			{Config: acctest.FakeConfig(f, "resource \"synology_notification_rule_template\" \"test\" {\n  name = \"x\"\n  enabled_events = []\n}\n"), ExpectError: regexp.MustCompile(`list at least one`)},
		},
	})

	if n := f.Calls(templateAPI + ".create"); n != 0 {
		t.Errorf("%d create calls; a refused template writes nothing", n)
	}
}

func TestNotificationVariables(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `resource "synology_notification_variables" "test" { url = "https://nas.example.com:5001" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, variablesAPI, "http_url", "https://nas.example.com:5001"),
					resource.TestCheckResourceAttr("synology_notification_variables.test", "company_name", "Synology"),
				),
			},
			{ResourceName: "synology_notification_variables.test", ImportState: true, ImportStateId: "notification_variables", ImportStateVerify: true},
		},
	})
}

// changeAfterPlan changes DSM once the plan is made, as a change in DSM
// between a saved plan and its apply would.
type changeAfterPlan func()

func (c changeAfterPlan) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	c()
}

func mailRotationConfig(f *dsmfake.Fake, enabled bool, port, password string, version int) string {
	portLine := ""
	if port != "" {
		portLine = "  smtp_port = " + port + "\n"
	}

	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_mail" "test" {
  enabled                  = %t
  smtp_server              = "192.0.2.25"
%s  smtp_auth_enabled        = true
  smtp_username            = "mailer"
  smtp_password_wo         = %q
  smtp_password_wo_version = %d
}
`, enabled, portLine, password, version))
}

// A write the engine's check refuses sends nothing, so the new password
// version is not saved and the next apply sends the password.
func TestNotificationMailRefusedWriteKeepsVersion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: mailRotationConfig(f, false, "", "first-pass", 1)},
			{
				// A new password and a port DSM keeps only while mail is on.
				Config:      mailRotationConfig(f, false, "2525", "second-pass", 2),
				ExpectError: regexp.MustCompile(`stores the SMTP port only while mail is enabled`),
			},
			{
				Config: mailRotationConfig(f, true, "2525", "second-pass", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					check(func() bool { return f.MailPassword("second-pass") }, "the refused apply saved smtp_password_wo_version = 2, so the password was never sent"),
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_password_wo_version", "2"),
				),
			},
		},
	})
}

// With OAuth on, a password rotation is refused, also when DSM shows every
// configured setting already; the version is kept, so the password goes out
// once OAuth is off.
func TestNotificationMailOAuthRotationRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	cfg := func(password string, version int) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_mail" "test" {
  smtp_server              = "192.0.2.25"
  smtp_password_wo         = %q
  smtp_password_wo_version = %d
}
`, password, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: cfg("first-pass", 1)},
			{
				PreConfig:   func() { f.ChangeSetting(mailAPI, "enable_oauth", true) },
				Config:      cfg("second-pass", 2),
				ExpectError: regexp.MustCompile(`OAuth`),
			},
			{
				PreConfig: func() { f.ChangeSetting(mailAPI, "enable_oauth", false) },
				Config:    cfg("second-pass", 2),
				Check:     check(func() bool { return f.MailPassword("second-pass") }, "the password refused under OAuth was never sent"),
			},
		},
	})
}

// A change of the SMTP account or of the authentication switch goes out only
// with the password: refused at plan time against state, and at apply time
// against DSM.
func TestNotificationMailAccountChangeNeedsPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: mailConfig(f, "mailer", "first-pass", 1, "[NAS]")},
			{
				Config:      mailConfig(f, "other", "first-pass", 1, "[NAS]"),
				ExpectError: regexp.MustCompile(`Changing smtp_username needs smtp_password_wo`),
			},
			{
				Config: mailConfig(f, "other", "second-pass", 2, "[NAS]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_username", "other"),
					check(func() bool { return f.MailPassword("second-pass") }, "the password was not sent with the new account"),
				),
			},
		},
	})

	// Created over a DSM with another account and no password configured.
	g := dsmfake.New(t)
	g.ChangeSetting(mailAPI, "smtp_auth", map[string]any{"enable": true, "user": "someone"})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(g),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(g, `resource "synology_notification_mail" "test" { smtp_username = "mailer" }`),
			ExpectError: regexp.MustCompile(`(?s)set\s+smtp_password_wo\s+and\s+change\s+smtp_password_wo_version`),
		}},
	})

	if n := g.Calls(mailAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a refused account change writes nothing", n)
	}
}

// A URL change DSM refuses is an error, although the readable settings show,
// and keeps the prior url_wo_version: the next apply sends the URL again.
func TestNotificationWebhookRefusedURLRotation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	oldURL, newURL := "https://hooks.example.invalid/old", "https://hooks.example.invalid/new"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: webhookConfig(f, "ops", oldURL, "", 1)},
			{
				PreConfig:   func() { f.FailOnce(webhookAPI+".set", 120) },
				Config:      webhookConfig(f, "ops", newURL, "", 2),
				ExpectError: regexp.MustCompile(`Updating DSM notification webhook`),
			},
			{
				Config: webhookConfig(f, "ops", newURL, "", 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: check(func() bool { return fmt.Sprint(f.WebhookConfig("ops")["url"]) == newURL },
					"DSM still calls the old URL after two applies of url_wo_version = 2"),
			},
		},
	})
}

// A body change DSM refuses is an error, and state keeps the prior body.
func TestNotificationWebhookRefusedBodyChange(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	cfg := func(body string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_webhook" "test" {
  name   = "ops"
  url_wo = "https://hooks.example.invalid/x"
  body   = %q
}
`, body))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: cfg("old")},
			{
				PreConfig:   func() { f.FailOnce(webhookAPI+".set", 120) },
				Config:      cfg("new"),
				ExpectError: regexp.MustCompile(`Updating DSM notification webhook`),
			},
			{
				Config: cfg("new"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: check(func() bool { return fmt.Sprint(f.WebhookConfig("ops")["req_param"]) == "new" }, "DSM never got the new body"),
			},
		},
	})
}

// A body DSM does not keep is not reported as written: the read-back
// compares it, state takes the body DSM shows, and the next apply sends the
// configured one again.
func TestNotificationWebhookBodyNotStored(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	cfg := func(body string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_webhook" "test" {
  name   = "ops"
  url_wo = "https://hooks.example.invalid/x"
  body   = %q
}
`, body))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: cfg("old")},
			{
				PreConfig:   func() { f.DropWebhookBodies(true) },
				Config:      cfg("new"),
				ExpectError: regexp.MustCompile(`did not show it`),
			},
			{
				PreConfig: func() { f.DropWebhookBodies(false) },
				Config:    cfg("new"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "body", "new"),
					check(func() bool { return fmt.Sprint(f.WebhookConfig("ops")["req_param"]) == "new" }, "DSM never got the new body"),
				),
			},
		},
	})
}

// A body DSM drops on a write that changed something else shows as drift
// too: state takes the body DSM shows, and the next apply sends the
// configured one again.
func TestNotificationWebhookBodyDroppedOnOtherChange(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	cfg := func(prefix string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_webhook" "test" {
  name   = "ops"
  url_wo = "https://hooks.example.invalid/x"
  body   = "x"
  prefix = %q
}
`, prefix))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: cfg("a")},
			{
				PreConfig:   func() { f.DropWebhookBodies(true) },
				Config:      cfg("b"),
				ExpectError: regexp.MustCompile(`DSM did not keep the webhook body`),
			},
			{
				PreConfig: func() { f.DropWebhookBodies(false) },
				Config:    cfg("b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: check(func() bool { return fmt.Sprint(f.WebhookConfig("ops")["req_param"]) == "x" }, "DSM never got the body back"),
			},
		},
	})
}

// A get sends no body and no Content-Type of its own; a Content-Type header
// of the configuration is DSM's to keep, and content_type stays as planned.
// A post carries content_type as its header, so a second one is refused.
func TestNotificationWebhookContentTypeHeader(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "synology_notification_webhook" "test" {
  name       = "ops"
  url_wo     = "https://hooks.example.invalid/x"
  method     = "get"
  headers_wo = { "Content-Type" = "text/plain" }
}
`),
				Check: resource.TestCheckResourceAttr("synology_notification_webhook.test", "content_type", "application/json"),
			},
		},
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_notification_webhook" "post" {
  name       = "ops-post"
  url_wo     = "https://hooks.example.invalid/x"
  headers_wo = { "content-type" = "text/plain" }
}
`),
			ExpectError: regexp.MustCompile(`(?s)set\s+content_type\s+instead\s+of\s+a\s+Content-Type\s+header`),
		}},
	})
}

// A webhook renamed in DSM under its id cannot be told from another one: it
// is refused, never changed or deleted, until it has its name back.
func TestNotificationWebhookReplacedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	url := "https://hooks.example.invalid/x"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: webhookConfig(f, "ops", url, "", 1)},
			{
				PreConfig:   func() { f.RenameWebhook("ops", "theirs") },
				Config:      webhookConfig(f, "ops", url, "[NAS]", 1),
				ExpectError: regexp.MustCompile(`(?s)webhook\s+with\s+id\s+1\s+is\s+named\s+"theirs".*will\s+not\s+change\s+or\s+delete\s+it`),
			},
			{
				PreConfig: func() { f.RenameWebhook("theirs", "ops") },
				Config:    webhookConfig(f, "ops", url, "[NAS]", 1),
				Check:     resource.TestCheckResourceAttr("synology_notification_webhook.test", "prefix", "[NAS]"),
			},
			{
				// An import binds to whatever DSM holds under the id.
				ResourceName: "synology_notification_webhook.test", ImportState: true, ImportStateId: "1",
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"url_wo_version", "body"},
			},
		},
	})

	if n := f.Calls(webhookAPI + ".set"); n != 1 {
		t.Errorf("%d set calls, want the one after the name came back", n)
	}
}

// A template renamed in DSM under its id is refused the same way.
func TestNotificationRuleTemplateReplacedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "disks", "DiskFull")},
			{
				PreConfig:   func() { f.RenameTemplate("disks", "theirs") },
				Config:      templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				ExpectError: regexp.MustCompile(`(?s)rule\s+template\s+with\s+id\s+4\s+is\s+named\s+"theirs".*will\s+not\s+change\s+or\s+delete\s+it`),
			},
			{
				PreConfig: func() { f.RenameTemplate("theirs", "disks") },
				Config:    templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				Check:     resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "2"),
			},
		},
	})
}

// An event the template holds that DSM's event list does not name is not
// managed: it never shows in state, so the plan stays empty, and an update
// leaves it as it was, since a set keeps the events it does not name.
func TestNotificationRuleTemplateUnlistedEvents(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	kept := func(want bool) resource.TestCheckFunc {
		return check(func() bool {
			on, held := f.TemplateEvent("disks", "RemovedPackageEvent")
			return held && on == want
		}, "the update changed the unlisted event; want it held and on=%v", want)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "disks", "DiskFull")},
			{
				PreConfig: func() { f.SetTemplateEvent("disks", "RemovedPackageEvent", true) },
				Config:    templateConfig(f, "disks", "DiskFull"),
				PlanOnly:  true,
			},
			{
				Config: templateConfig(f, "disks", "DiskFull", "SystemBoot"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "2"),
					kept(true),
				),
			},
			{
				PreConfig: func() { f.SetTemplateEvent("disks", "RemovedPackageEvent", false) },
				Config:    templateConfig(f, "disks", "SystemBoot"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "1"),
					kept(false),
				),
			},
		},
	})
}

// The events are authoritative: an apply that finds them changed in DSM
// since the plan stops instead of overwriting the change.
func TestNotificationRuleTemplateEventsChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "disks", "DiskFull")},
			{
				Config: templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{changeAfterPlan(func() { f.SetTemplateEvent("disks", "SystemBoot", true) })},
				},
				ExpectError: regexp.MustCompile(`Rule template events changed after the plan`),
			},
		},
	})

	if n := f.Calls(templateAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; the stale apply must write nothing", n)
	}
}

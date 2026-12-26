package notification_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// TestAccNotificationMail points mail at an SMTP server in a documentation
// range, where nothing answers, and puts DSM's settings back. It never sends
// a test mail and never turns on the welcome mail. It sets an SMTP password,
// which DSM never returns, so it runs only on a DSM without SMTP
// authentication: a password configured there could not be put back. An
// account named with the test prefix is a killed run's own leftover; that
// run started from authentication off with no account, the only state the
// test runs from, so that is put back before the snapshot.
func TestAccNotificationMail(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	before, err := dsmnotification.GetMail(context.Background(), c)
	if err != nil {
		t.Fatalf("reading the mail settings: %v", err)
	}

	if before.AuthUser != nil && strings.HasPrefix(*before.AuthUser, acctest.Prefix) {
		clearLeftoverSMTPAccount(t, c, before)
	} else if (before.AuthEnabled != nil && *before.AuthEnabled) || (before.AuthUser != nil && *before.AuthUser != "") {
		t.Skip("DSM has SMTP authentication configured: the test would overwrite its SMTP password, which DSM never returns, " +
			"so it could not put it back. Run it on a DSM without SMTP authentication.")
	}

	read := func(ctx context.Context) (dsmnotification.Mail, error) {
		m, err := dsmnotification.GetMail(ctx, c)
		if err == nil && m.OAuth != nil && *m.OAuth {
			return m, fmt.Errorf("mail uses OAuth; the test runs only on a DSM without it")
		}

		return m, err
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, m dsmnotification.Mail) error {
		now, err := dsmnotification.GetMail(ctx, c)
		if err != nil {
			return err
		}

		// DSM stores the port only while mail is enabled: restore the port
		// with mail enabled on a documentation address first.
		if m.Enabled != nil && !*m.Enabled {
			first := m
			doc, on := "192.0.2.25", true
			first.Server, first.Enabled = &doc, &on

			if err := dsmnotification.SetMail(ctx, c, first, now, nil); err != nil {
				return err
			}
		}

		return dsmnotification.SetMail(ctx, c, m, now, nil)
	})

	config := func(user, prefix string, version int) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_notification_mail" "test" {
  enabled                  = true
  smtp_server              = "192.0.2.25"
  smtp_port                = 2525
  smtp_tls                 = false
  verify_certificate       = false
  smtp_auth_enabled        = true
  smtp_username            = %q
  smtp_password_wo         = "tfacc-Acc-Pw-1"
  smtp_password_wo_version = %d
  sender_email             = "tfacc-sender@example.com"
  sender_name              = "tfacc"
  subject_prefix           = %q
  send_welcome_mail        = false
}
`, user, version, prefix))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config("tfacc-user", "[tfacc]", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_server", "192.0.2.25"),
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_port", "2525"),
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_username", "tfacc-user"),
					resource.TestCheckNoResourceAttr("synology_notification_mail.test", "smtp_password_wo"),
				),
			},
			{
				ResourceName: "synology_notification_mail.test", ImportState: true, ImportStateId: "notification_mail",
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"smtp_password_wo_version"},
			},
			{
				Config: config("tfacc-user", "[tfacc-2]", 2),
				Check:  resource.TestCheckResourceAttr("synology_notification_mail.test", "subject_prefix", "[tfacc-2]"),
			},
			{
				// Another account with the same version goes out without the password.
				Config: config("tfacc-user-2", "[tfacc-2]", 2),
				Check:  resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_username", "tfacc-user-2"),
			},
		},
	})
}

// clearLeftoverSMTPAccount turns SMTP authentication off with no account, as
// a run of TestAccNotificationMail starts, and reads it back.
func clearLeftoverSMTPAccount(t *testing.T, c *client.Client, now dsmnotification.Mail) {
	t.Helper()

	ctx := context.Background()
	off, none := false, ""

	if err := dsmnotification.SetMail(ctx, c, dsmnotification.Mail{AuthEnabled: &off, AuthUser: &none}, now, nil); err != nil {
		t.Fatalf("clearing a killed run's SMTP account: %v", err)
	}

	done, err := kit.Converge(ctx, time.Minute, func(ctx context.Context) (bool, error) {
		m, err := dsmnotification.GetMail(ctx, c)
		if err != nil {
			return false, err
		}

		return m.AuthEnabled != nil && !*m.AuthEnabled && m.AuthUser != nil && *m.AuthUser == "", nil
	})
	if err != nil || !done {
		t.Fatalf("DSM does not show SMTP authentication off with no account after clearing a killed run's account (%v); clear it by hand in DSM", err)
	}
}

// TestClearLeftoverSMTPAccount runs the mail acceptance test's clean-up of a
// killed run's SMTP account on the fake: authentication goes off with no
// account, and the rest of the leftover stays as found.
func TestClearLeftoverSMTPAccount(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	now, err := dsmnotification.GetMail(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	on, server, user, pw := true, "192.0.2.25", acctest.Prefix+"user", acctest.Prefix+"Acc-Pw-1"
	leftover := dsmnotification.Mail{Enabled: &on, Server: &server, AuthEnabled: &on, AuthUser: &user}

	if err := dsmnotification.SetMail(ctx, c, leftover, now, &pw); err != nil {
		t.Fatal(err)
	}

	before, err := dsmnotification.GetMail(ctx, c)
	if err != nil || before.AuthEnabled == nil || !*before.AuthEnabled || dsmtest.Str(before.AuthUser) != user {
		t.Fatalf("the fake does not hold the leftover account: %+v, %v", before, err)
	}

	clearLeftoverSMTPAccount(t, c, before)

	after, err := dsmnotification.GetMail(ctx, c)
	if err != nil || after.AuthEnabled == nil || *after.AuthEnabled || dsmtest.Str(after.AuthUser) != "" {
		t.Fatalf("after the clean-up DSM's SMTP authentication reads %v, user %q, %v; want off with no account",
			after.AuthEnabled, dsmtest.Str(after.AuthUser), err)
	}

	if dsmtest.Str(after.Server) != server || after.Enabled == nil || !*after.Enabled {
		t.Errorf("the clean-up changed more than the account: server %q, enabled %v", dsmtest.Str(after.Server), after.Enabled)
	}
}

// TestAccNotificationWebhook creates, changes, imports and deletes a webhook
// to a host that cannot exist. It never sends a test message.
func TestAccNotificationWebhook(t *testing.T) {
	c, token := acctest.Setup(t, acctest.NotificationWebhooks)
	name := acctest.Prefix + token + "-hook"

	// The write guard cannot see the URL, a secret: the test checks it.
	url := acctest.CheckWebhookURL(t, "https://"+name+".example.invalid/hook?token=abc")

	config := func(prefix string) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_notification_webhook" "test" {
  name             = %q
  url_wo           = %q
  url_wo_version   = 1
  body             = jsonencode({ text = "@@TEXT@@" })
  headers_wo       = { "X-Probe" = "1" }
  rule_template_id = 3
  prefix           = %q
}
`, name, url, prefix))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy:             acctest.CheckGone(c, acctest.NotificationWebhooks, name),
		Steps: []resource.TestStep{
			{
				Config: config("[tfacc]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("synology_notification_webhook.test", "id"),
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "content_type", "application/json"),
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "rule_template_id", "3"),
				),
			},
			{
				Config: config("[tfacc-2]"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr("synology_notification_webhook.test", "prefix", "[tfacc-2]"),
			},
			{
				ResourceName: "synology_notification_webhook.test", ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"url_wo_version"},
			},
		},
	})
}

// TestAccNotificationRuleTemplate creates, renames, imports and deletes a
// rule template.
func TestAccNotificationRuleTemplate(t *testing.T) {
	c, token := acctest.Setup(t, acctest.NotificationTemplates)
	name := acctest.Prefix + token + "-rules"

	config := func(name, events string) string {
		return acctest.LiveConfig(fmt.Sprintf("resource \"synology_notification_rule_template\" \"test\" {\n  name           = %q\n  enabled_events = [%s]\n}\n", name, events))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy:             acctest.CheckGone(c, acctest.NotificationTemplates, name, name+"-2"),
		Steps: []resource.TestStep{
			{
				Config: config(name, `"AutoBlockAdd", "AutoBlockDatabaseRulesWarning"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("synology_notification_rule_template.test", "id"),
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "2"),
				),
			},
			{
				Config: config(name+"-2", `"AutoBlockAdd"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "name", name+"-2"),
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "1"),
				),
			},
			{ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateVerify: true},
			{ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

// TestAccNotificationVariables changes the company name and puts it back.
func TestAccNotificationVariables(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmnotification.Variables, error) {
			return dsmnotification.GetVariables(ctx, c)
		},
		func(ctx context.Context, v dsmnotification.Variables) error {
			return dsmnotification.SetVariables(ctx, c, v)
		})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig("resource \"synology_notification_variables\" \"test\" {\n  company_name = \"tfacc-lab\"\n}\n"),
				Check:  resource.TestCheckResourceAttr("synology_notification_variables.test", "company_name", "tfacc-lab"),
			},
			{ResourceName: "synology_notification_variables.test", ImportState: true, ImportStateId: "notification_variables", ImportStateVerify: true},
			{ResourceName: "synology_notification_variables.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

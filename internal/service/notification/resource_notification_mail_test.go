package notification_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/service/notification"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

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
		// The acceptance tests' write guard admits a documentation address only.
		"real server": {`smtp_server = "smtp.example.com"`, `is\s+not\s+inside\s+a\s+documentation\s+range`, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.oauth {
				f.ChangeSetting(mailAPI, "enable_oauth", true)
			}

			factories := acctest.FakeFactories(f)
			if name == "real server" {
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

func TestNotificationMailValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		values map[string]tftypes.Value
		want   string
	}{
		"valid":     {map[string]tftypes.Value{"smtp_port": number(65535), "sender_email": str("nas@example.com")}, ""},
		"port low":  {map[string]tftypes.Value{"smtp_port": number(0)}, "smtp_port must be between 1 and 65535; got 0."},
		"port high": {map[string]tftypes.Value{"smtp_port": number(65536)}, "smtp_port must be between 1 and 65535; got 65536."},
		"sender":    {map[string]tftypes.Value{"sender_email": str("not an address")}, "sender_email must be an e-mail address."},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			checkConfig(t, notification.NewNotificationMailResource(), tc.values, tc.want)
		})
	}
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

// A change of the SMTP account or of the authentication switch goes out
// without the password, unless its version changes too. The write then has no
// password field: the fake would store an empty one, and it keeps the old one.
func TestNotificationMailAccountChangeWithoutPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	authIs := func(enabled bool, user string) resource.TestCheckFunc {
		return holds(f, mailAPI, "smtp_auth", map[string]any{"enable": enabled, "user": user})
	}
	passwordKept := check(func() bool { return f.MailPassword("first-pass") }, "a write without a new version changed DSM's password")
	noPassword := func(enabled bool, user string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_mail" "test" {
  smtp_auth_enabled = %t
  smtp_username     = %q
}
`, enabled, user))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: mailConfig(f, "mailer", "first-pass", 1, "[NAS]"), Check: passwordKept},
			{
				// The password is configured, but its version is the same.
				Config: mailConfig(f, "other", "first-pass", 1, "[NAS]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_username", "other"),
					authIs(true, "other"), passwordKept,
				),
			},
			{
				// No password is configured.
				Config: noPassword(true, "third"),
				Check:  resource.ComposeAggregateTestCheckFunc(authIs(true, "third"), passwordKept),
			},
			{
				Config:      noPassword(false, "third"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`DSM keeps no SMTP account while SMTP\s+authentication is off`),
			},
			{
				// DSM drops the account with the authentication.
				Config: acctest.FakeConfig(f, "resource \"synology_notification_mail\" \"test\" {\n  smtp_auth_enabled = false\n}\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_mail.test", "smtp_username", ""),
					authIs(false, ""), passwordKept,
				),
			},
			{
				// The configuration leaves the authentication to DSM, which has it off.
				Config:      acctest.FakeConfig(f, "resource \"synology_notification_mail\" \"test\" {\n  smtp_username = \"third\"\n}\n"),
				ExpectError: regexp.MustCompile(`DSM\s+keeps\s+no\s+SMTP\s+account`),
			},
			{
				// With a new version the password goes out beside the account.
				Config: mailConfig(f, "other", "second-pass", 2, "[NAS]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					authIs(true, "other"),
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
			Config: acctest.FakeConfig(g, "resource \"synology_notification_mail\" \"test\" {\n  smtp_username = \"mailer\"\n}\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				holds(g, mailAPI, "smtp_auth", map[string]any{"enable": true, "user": "mailer"}),
				acctest.FakeCalls(g, mailAPI+".set", 1),
			),
		}},
	})
}

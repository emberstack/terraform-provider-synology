package notification_test

import (
	"context"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func ptr[T any](v T) *T { return &v }

// restoreMail puts mail back to m. DSM stores the port only while mail is
// enabled, so disabled mail is restored in two writes: the port with mail
// enabled on a documentation address, then the rest.
func restoreMail(ctx context.Context, c *client.Client, m notification.Mail) error {
	now, err := notification.GetMail(ctx, c)
	if err != nil {
		return err
	}

	if m.Enabled != nil && !*m.Enabled {
		first := m
		first.Enabled, first.Server = ptr(true), ptr("192.0.2.25")

		if err := notification.SetMail(ctx, c, first, now, nil); err != nil {
			return err
		}
	}

	return notification.SetMail(ctx, c, m, now, nil)
}

// mailContract sets mail to an SMTP server in a documentation range, where
// nothing can answer, and puts DSM's settings back. It never sends a test
// mail, and never turns on the welcome mail.
func mailContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := notification.GetMail(ctx, c)
	if err != nil || before.Enabled == nil || before.Server == nil || before.AuthUser == nil || before.OAuth == nil {
		t.Fatalf("get mail = %+v, %v", before, err)
	}

	if *before.OAuth {
		t.Fatalf("mail uses OAuth; the contract runs only on a DSM without it")
	}

	restore := before
	restore.OAuth = nil

	t.Cleanup(func() {
		if err := restoreMail(ctx, c, restore); err != nil {
			t.Errorf("restoring mail: %v", err)
		}
	})

	want := notification.Mail{
		Enabled: ptr(true), Server: ptr("192.0.2.25"), Port: ptr(int64(2525)), TLS: ptr(false), VerifyCert: ptr(false),
		AuthEnabled: ptr(true), AuthUser: ptr("tfacc-user"),
		SenderEmail: ptr("tfacc-sender@example.com"), SenderName: ptr("tfacc"), SubjectPrefix: ptr("[tfacc]"), WelcomeMail: ptr(false),
	}

	if err := notification.SetMail(ctx, c, want, before, ptr("tfacc-Probe-Pw-1")); err != nil {
		t.Fatalf("set mail: %v", err)
	}

	got, err := notification.GetMail(ctx, c)
	if err != nil || !dsmtest.True(got.Enabled) || dsmtest.Str(got.Server) != "192.0.2.25" || got.Port == nil || *got.Port != 2525 ||
		!dsmtest.True(got.AuthEnabled) || dsmtest.Str(got.AuthUser) != "tfacc-user" || dsmtest.Str(got.SenderEmail) != "tfacc-sender@example.com" ||
		dsmtest.Str(got.SubjectPrefix) != "[tfacc]" || dsmtest.True(got.WelcomeMail) {
		t.Errorf("after set mail reads %+v, %v", got, err)
	}

	// A change of one field, sent as the whole form without smtp_auth, keeps
	// the authentication.
	if err := notification.SetMail(ctx, c, notification.Mail{SenderName: ptr("tfacc-2")}, got, nil); err != nil {
		t.Errorf("set sender name: %v", err)
	}

	if got, err := notification.GetMail(ctx, c); err != nil || dsmtest.Str(got.SenderName) != "tfacc-2" || dsmtest.Str(got.Server) != "192.0.2.25" ||
		!dsmtest.True(got.AuthEnabled) || dsmtest.Str(got.AuthUser) != "tfacc-user" {
		t.Errorf("after a change of the sender name mail reads %+v, %v", got, err)
	}

	// The account and the authentication flag each change without the password.
	if err := notification.SetMail(ctx, c, notification.Mail{AuthUser: ptr("tfacc-user-2")}, got, nil); err != nil {
		t.Errorf("set the SMTP account without a password: %v", err)
	}

	account, err := notification.GetMail(ctx, c)
	if err != nil || !dsmtest.True(account.AuthEnabled) || dsmtest.Str(account.AuthUser) != "tfacc-user-2" {
		t.Errorf("after a change of the SMTP account mail reads %+v, %v", account, err)
	}

	if err := notification.SetMail(ctx, c, notification.Mail{AuthEnabled: ptr(false)}, account, nil); err != nil {
		t.Errorf("turn SMTP authentication off without a password: %v", err)
	}

	// DSM drops the account with it, although the write names it.
	if got, err := notification.GetMail(ctx, c); err != nil || got.AuthEnabled == nil || *got.AuthEnabled || got.AuthUser == nil || *got.AuthUser != "" {
		t.Errorf("after turning SMTP authentication off mail has authentication %v and account %q, %v; want it off and no account",
			dsmtest.True(got.AuthEnabled), dsmtest.Str(got.AuthUser), err)
	}

	// With mail disabled DSM keeps the port it has and ignores the one sent.
	if err := notification.SetMail(ctx, c, notification.Mail{Enabled: ptr(false), Port: ptr(int64(2626))}, got, nil); err != nil {
		t.Errorf("disable mail with another port: %v", err)
	}

	if got, err := notification.GetMail(ctx, c); err != nil || got.Enabled == nil || *got.Enabled || got.Port == nil || *got.Port != 2525 {
		t.Errorf("after disabling mail with another port mail reads %+v, %v; want the port as it was", got, err)
	}
}

// webhookContract creates, changes and deletes a webhook to a host that
// cannot exist. It never sends a test notification.
func webhookContract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	name := dsmtest.Prefix + token + "-hook"

	if _, err := notification.ListWebhooks(ctx, c); err != nil {
		t.Fatalf("list webhooks: %v", err)
	}

	// The write guard cannot see the URL, a secret: the test checks it.
	url := acctest.CheckWebhookURL(t, "https://"+dsmtest.Prefix+token+".example.invalid/hook?token=abc")

	spec := notification.WebhookSpec{
		Name: name, Type: "custom", URL: client.NewSecret(url),
		Method: "post", ContentType: "application/json", Headers: []string{"X-Probe:1"}, Body: `{"text":"@@TEXT@@"}`,
		TemplateID: notification.TemplateCritical, Prefix: "[tfacc]", SSL: true,
	}

	if err := notification.CreateWebhook(ctx, c, spec); err != nil {
		t.Fatalf("create webhook: %v", err)
	}

	hooks, err := notification.ListWebhooks(ctx, c)
	if err != nil {
		t.Fatalf("list webhooks: %v", err)
	}

	i := slices.IndexFunc(hooks, func(h notification.Webhook) bool { return h.Name == name })
	if i < 0 {
		t.Fatalf("the webhook is not listed after create")
	}

	h := hooks[i]
	if dsmtest.Str(h.Type) != "custom" || dsmtest.Str(h.Method) != "post" || dsmtest.Str(h.ContentType) != "application/json" ||
		dsmtest.Str(h.Prefix) != "[tfacc]" || dsmtest.Str(h.Body) != spec.Body || h.TemplateID == nil || *h.TemplateID != notification.TemplateCritical {
		t.Errorf("after create the webhook reads %+v", h)
	}

	// A second name for both refusals: create and set of a taken one.
	if err := notification.CreateWebhook(ctx, c, spec); client.ErrorCode(err) != notification.CodeWebhookExists {
		t.Errorf("a second create of the same name answered %v, want code %d", err, notification.CodeWebhookExists)
	}

	// DSM takes a method and a content type its page does not offer.
	other := spec
	other.Name, other.Method, other.ContentType = name+"-2", "put", "text/plain"

	if err := notification.CreateWebhook(ctx, c, other); err != nil {
		t.Fatalf("create webhook with put: %v", err)
	}

	hooks, err = notification.ListWebhooks(ctx, c)
	if err != nil {
		t.Fatalf("list webhooks: %v", err)
	}

	if i := slices.IndexFunc(hooks, func(h notification.Webhook) bool { return h.Name == other.Name }); i < 0 {
		t.Error("the put webhook is not listed after create")
	} else {
		if h := hooks[i]; dsmtest.Str(h.Method) != "put" || dsmtest.Str(h.ContentType) != "text/plain" || dsmtest.Str(h.Body) != other.Body {
			t.Errorf("after create the put webhook reads %+v", h)
		}

		if err := notification.SetWebhook(ctx, c, hooks[i].ID, spec); client.ErrorCode(err) != notification.CodeWebhookExists {
			t.Errorf("a set of a taken name answered %v, want code %d", err, notification.CodeWebhookExists)
		}

		if err := notification.DeleteWebhook(ctx, c, hooks[i].ID); err != nil {
			t.Errorf("delete the put webhook: %v", err)
		}
	}

	spec.Prefix, spec.TemplateID = "[tfacc-2]", notification.TemplateWarning
	if err := notification.SetWebhook(ctx, c, h.ID, spec); err != nil {
		t.Fatalf("set webhook: %v", err)
	}

	if got, found, err := notification.FindWebhook(ctx, c, h.ID); err != nil || !found || dsmtest.Str(got.Prefix) != "[tfacc-2]" ||
		got.TemplateID == nil || *got.TemplateID != notification.TemplateWarning || got.Name != name {
		t.Errorf("after set the webhook reads %+v, %v, %v", got, found, err)
	}

	if err := notification.DeleteWebhook(ctx, c, h.ID); err != nil {
		t.Fatalf("delete webhook: %v", err)
	}

	if _, found, err := notification.FindWebhook(ctx, c, h.ID); err != nil || found {
		t.Errorf("after delete the webhook is found %v, %v", found, err)
	}
}

// templateContract creates, changes and deletes a rule template, and sets the
// message variables to what DSM has.
func templateContract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	name := dsmtest.Prefix + token + "-rules"

	events, err := notification.Events(ctx, c)
	if err != nil || len(events) < 3 {
		t.Fatalf("events = %d, %v", len(events), err)
	}

	list, err := notification.ListTemplates(ctx, c)
	if err != nil || len(list) < 3 || !list[0].BuiltIn || list[0].ID != notification.TemplateAll {
		t.Fatalf("templates = %+v, %v", list, err)
	}

	enabled := events[:3]

	id, err := notification.CreateTemplate(ctx, c, name, events, enabled)
	if err != nil {
		t.Fatalf("create template: %v", err)
	}

	got, found, err := notification.GetTemplate(ctx, c, id)
	if err != nil || !found || got.Name != name || got.BuiltIn || !slices.Equal(got.Enabled, enabled) {
		t.Errorf("after create the template reads %+v, %v, %v", got, found, err)
	}

	if _, err := notification.CreateTemplate(ctx, c, name, events, enabled); client.ErrorCode(err) != notification.CodeTemplateExists {
		t.Errorf("a second create of the same name answered %v, want code %d", err, notification.CodeTemplateExists)
	}

	// A template may have no events.
	empty, err := notification.CreateTemplate(ctx, c, name+"-0", events, nil)
	if err != nil {
		t.Fatalf("create template without events: %v", err)
	}

	if got, _, err := notification.GetTemplate(ctx, c, empty); err != nil || len(got.Enabled) != 0 {
		t.Errorf("the template without events reads %+v, %v", got, err)
	}

	if err := notification.SetTemplate(ctx, c, empty, name, events, nil); client.ErrorCode(err) != notification.CodeTemplateExists {
		t.Errorf("a set of a taken name answered %v, want code %d", err, notification.CodeTemplateExists)
	}

	if err := notification.DeleteTemplate(ctx, c, empty); err != nil {
		t.Errorf("delete the template without events: %v", err)
	}

	renamed := name + "-2"
	if err := notification.SetTemplate(ctx, c, id, renamed, events, events[1:2]); err != nil {
		t.Fatalf("set template: %v", err)
	}

	if got, _, err := notification.GetTemplate(ctx, c, id); err != nil || got.Name != renamed || !slices.Equal(got.Enabled, events[1:2]) {
		t.Errorf("after set the template reads %+v, %v", got, err)
	}

	if err := notification.DeleteTemplate(ctx, c, id); err != nil {
		t.Fatalf("delete template: %v", err)
	}

	if _, found, err := notification.GetTemplate(ctx, c, id); err != nil || found {
		t.Errorf("after delete the template is found %v, %v", found, err)
	}

	v, err := notification.GetVariables(ctx, c)
	if err != nil || v.CompanyName == nil || v.URL == nil {
		t.Fatalf("get variables = %+v, %v", v, err)
	}

	if err := notification.SetVariables(ctx, c, v); err != nil {
		t.Errorf("set variables: %v", err)
	}
}

func TestNotificationContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	mailContract(t, c)
	webhookContract(t, c, "fake")
	templateContract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Notification.Mail.Conf.", "SYNO.Core.Notification.Push.Webhook.Provider.",
		"SYNO.Core.Notification.Advance.FilterSettings.", "SYNO.Core.Notification.Advance.Variables.")
}

func TestAccNotificationContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t, acctest.NotificationWebhooks, acctest.NotificationTemplates)

	mailContract(t, c)
	webhookContract(t, c, token)
	templateContract(t, c, token)
}

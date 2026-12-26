package notification_test

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/service/notification"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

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

func secondWebhook(name string) string {
	return fmt.Sprintf(`
resource "synology_notification_webhook" "second" {
  name   = %q
  url_wo = "https://b.example.invalid/"
}
`, name)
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
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"url_wo_version"},
			},
			{
				// A body changed in DSM is drift, put back in place.
				PreConfig: func() { f.ChangeWebhookBody("ops", "theirs") },
				Config:    webhookConfig(f, "ops", "http://hooks.example.invalid/y", "[NAS2]", 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: stored("req_param", `{"text":"@@TEXT@@"}`),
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

// A webhook of that name in DSM is never adopted.
func TestNotificationWebhookExists(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: webhookConfig(f, "ops", "https://a.example.invalid/", "", 1)},
			{
				Config:      webhookConfig(f, "ops", "https://a.example.invalid/", "", 1) + secondWebhook("ops"),
				ExpectError: regexp.MustCompile(`DSM already has a webhook named "ops"`),
			},
		},
	})
}

// Terraform makes two webhooks of one configuration at the same time. A create
// is found by its name, so the second waits for the first and is then refused,
// rather than both taking the same webhook.
func TestNotificationWebhookSameNameTwice(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      webhookConfig(f, "ops", "https://a.example.invalid/", "", 1) + secondWebhook("ops"),
			ExpectError: regexp.MustCompile(`DSM already has a webhook named "ops"`),
		}},
	})

	if n := f.Calls(webhookAPI + ".create"); n != 1 {
		t.Errorf("%d create calls, want one", n)
	}
}

// A rename to another webhook's name is refused before anything is sent.
func TestNotificationWebhookNameTaken(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	first := webhookConfig(f, "ops", "https://a.example.invalid/", "", 1)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: first + secondWebhook("other")},
			{Config: first + secondWebhook("ops"), ExpectError: regexp.MustCompile(`another\s+webhook\s+named\s+"ops"`)},
		},
	})

	if n := f.Calls(webhookAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a refused rename writes nothing", n)
	}
}

// A webhook deleted in DSM between the plan and its apply is not written.
func TestNotificationWebhookGoneAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	url := "https://hooks.example.invalid/x"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: webhookConfig(f, "ops", url, "", 1)},
			{
				Config: webhookConfig(f, "ops", url, "[NAS]", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.RemoveWebhook("ops") })},
				},
				ExpectError: regexp.MustCompile(`Webhook\s+1\s+was\s+deleted\s+outside\s+Terraform`),
			},
		},
	})

	if n := f.Calls(webhookAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a webhook that is gone must not be written", n)
	}
}

func TestNotificationWebhookValidation(t *testing.T) {
	t.Parallel()

	header := func(name, value string) tftypes.Value {
		return tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{name: str(value)})
	}

	cases := map[string]struct {
		values map[string]tftypes.Value
		want   string
	}{
		"valid":                 {nil, ""},
		"get with content type": {map[string]tftypes.Value{"method": str("get"), "headers_wo": header("Content-Type", "text/plain")}, ""},
		"type":                  {map[string]tftypes.Value{"type": str("sms")}, `type must be one of "custom"`},
		"url":                   {map[string]tftypes.Value{"url_wo": str("ftp://x.example.invalid/")}, "url_wo must be an http or https URL."},
		"method":                {map[string]tftypes.Value{"method": str("trace")}, `method must be one of "post"`},
		"content type":          {map[string]tftypes.Value{"content_type": str("")}, "content_type must not be empty"},
		"interval":              {map[string]tftypes.Value{"interval_minutes": number(-1)}, "interval_minutes must not be negative."},
		"header name":           {map[string]tftypes.Value{"headers_wo": header("a:b", "c")}, "A header name must not"},
		"header value":          {map[string]tftypes.Value{"headers_wo": header("a", "b\r\nc: d")}, "a value must not hold a line break"},
		"put, plain text":       {map[string]tftypes.Value{"method": str("put"), "content_type": str("text/plain")}, ""},
		"post content type":     {map[string]tftypes.Value{"headers_wo": header("content-type", "text/plain")}, "set content_type instead"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			values := map[string]tftypes.Value{"name": str("ops"), "url_wo": str("https://x.example.invalid/")}
			maps.Copy(values, tc.values)

			checkConfig(t, notification.NewNotificationWebhookResource(), values, tc.want)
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

// An import reads the body DSM has, so a configuration with that body plans
// nothing, and one without a body empties it.
func TestNotificationWebhookImportedBodyUnset(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	name, url := acctest.Prefix+"ops", "https://hooks.example.invalid/x"

	err := dsmnotification.CreateWebhook(context.Background(), c, dsmnotification.WebhookSpec{
		Name: name, Type: "custom", URL: client.NewSecret(url), Method: "post", ContentType: "application/json",
		Body: "theirs", TemplateID: dsmnotification.TemplateAll, SSL: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := func(body string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_notification_webhook" "test" {
  name   = %q
  url_wo = %q
%s}
`, name, url, body))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:             cfg(""),
				ResourceName:       "synology_notification_webhook.test",
				ImportState:        true,
				ImportStateId:      "1",
				ImportStatePersist: true,
			},
			{
				Config:           cfg("  body   = \"theirs\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr("synology_notification_webhook.test", "body", "theirs"),
			},
			{
				Config: cfg(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_webhook.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "body", ""),
					check(func() bool { return fmt.Sprint(f.WebhookConfig(name)["req_param"]) == "" }, "DSM still has the body"),
				),
			},
		},
	})
}

// A get sends no body and no Content-Type of its own; a Content-Type header
// of the configuration is DSM's to keep, and body and content_type stay as
// planned.
func TestNotificationWebhookGet(t *testing.T) {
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
  body       = "unsent"
  headers_wo = { "Content-Type" = "text/plain" }
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "content_type", "application/json"),
					resource.TestCheckResourceAttr("synology_notification_webhook.test", "body", "unsent"),
					check(func() bool { return fmt.Sprint(f.WebhookConfig("ops")["req_param"]) == "" }, "a get sent the body"),
				),
			},
		},
	})
}

// A webhook renamed in DSM under its id cannot be told from another one: it
// is refused, never changed or deleted, until it has its name back.
func TestNotificationWebhookReplacedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	url := "https://hooks.example.invalid/x"
	refused := regexp.MustCompile(`(?s)webhook\s+with\s+id\s+1\s+is\s+named\s+"theirs".*will\s+not\s+change\s+or\s+delete\s+it`)
	renamed := []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.RenameWebhook("ops", "theirs") })}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: webhookConfig(f, "ops", url, "", 1)},
			{
				PreConfig:   func() { f.RenameWebhook("ops", "theirs") },
				Config:      webhookConfig(f, "ops", url, "[NAS]", 1),
				ExpectError: refused,
			},
			{
				PreConfig: func() { f.RenameWebhook("theirs", "ops") },
				Config:    webhookConfig(f, "ops", url, "[NAS]", 1),
				Check:     resource.TestCheckResourceAttr("synology_notification_webhook.test", "prefix", "[NAS]"),
			},
			{
				// An import binds to whatever DSM holds under the id.
				ResourceName: "synology_notification_webhook.test", ImportState: true, ImportStateId: "1",
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"url_wo_version"},
			},
			{
				// Renamed between the plan and its apply: an update,
				Config:           webhookConfig(f, "ops", url, "[NAS2]", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: renamed},
				ExpectError:      refused,
			},
			{
				// and a destroy.
				PreConfig:        func() { f.RenameWebhook("theirs", "ops") },
				Config:           webhookConfig(f, "ops", url, "[NAS]", 1),
				Destroy:          true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: renamed},
				ExpectError:      refused,
			},
			{
				PreConfig: func() { f.RenameWebhook("theirs", "ops") },
				Config:    webhookConfig(f, "ops", url, "[NAS]", 1),
			},
		},
	})

	if n := f.Calls(webhookAPI + ".set"); n != 1 {
		t.Errorf("%d set calls, want the one after the name came back first", n)
	}
}

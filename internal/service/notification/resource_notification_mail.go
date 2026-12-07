// Package notification holds synology_notification_mail,
// synology_notification_webhook, synology_notification_rule_template and
// synology_notification_variables: Control Panel > Notification.
package notification

import (
	"context"
	"net/mail"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewNotificationMailResource,
		NewNotificationRuleTemplateResource,
		NewNotificationVariablesResource,
		NewNotificationWebhookResource,
	},
}

// NewNotificationMailResource returns the synology_notification_mail
// resource.
func NewNotificationMailResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "notification_mail",
		Group:    "notification_mail",
		Kind:     "mail notification settings",
		Description: "E-mail delivery of notifications through an SMTP server (Control Panel > Notification > Email). " +
			"Sign-in with Google or Microsoft (OAuth) is not managed: while DSM uses it, the resource refuses to write. " +
			"Recipients are not managed here. The provider never sends a test mail.",
		Settings: []settingsgroup.Setting{
			{Name: "enabled", Kind: settingsgroup.Bool, Description: "Whether DSM sends notifications by e-mail."},
			{Name: "smtp_server", Kind: settingsgroup.String, Description: "The SMTP server's host name or address."},
			{Name: "smtp_port", Kind: settingsgroup.Int, Description: "The SMTP server's port, 1-65535, such as 25, 465 or 587."},
			{Name: "smtp_tls", Kind: settingsgroup.Bool, Description: "Whether DSM connects to the SMTP server over SSL/TLS."},
			{Name: "verify_certificate", Kind: settingsgroup.Bool, Description: "Whether DSM verifies the SMTP server's certificate."},
			{Name: "smtp_auth_enabled", Kind: settingsgroup.Bool, Description: "Whether DSM signs in to the SMTP server."},
			{Name: "smtp_username", Kind: settingsgroup.String, Description: "The account DSM signs in to the SMTP server with."},
			{Name: "sender_email", Kind: settingsgroup.String, Description: "The sender's e-mail address."},
			{Name: "sender_name", Kind: settingsgroup.String, Description: "The sender's name."},
			{Name: "subject_prefix", Kind: settingsgroup.String, Description: "Text DSM puts before every subject, such as `[NAS]`."},
			{Name: "send_welcome_mail", Kind: settingsgroup.Bool, Description: "Whether DSM mails new users a welcome message."},
		},
		Secrets: []settingsgroup.Secret{
			{
				Name: "smtp_password_wo",
				Description: "The password of `smtp_username` on the SMTP server; DSM keeps the stored one when it is not sent. " +
					"A change of `smtp_username` or `smtp_auth_enabled` is refused unless the password is sent with it, with a new " +
					"`smtp_password_wo_version`.",
				SentWith: []string{"smtp_auth_enabled", "smtp_username"},
			},
		},
		Read: readMail,
		Check: func(current, want settingsgroup.Values) error {
			if oauth, _ := current["oauth"].(bool); oauth {
				return kit.Problemf("DSM signs in to the mail server with OAuth (Google or Microsoft), which the provider does not manage; " +
					"writing the SMTP settings would drop that sign-in, so change mail in Control Panel > Notification instead")
			}

			// DSM stores the port only while mail is enabled.
			enabled := settingsgroup.BoolOf(want, "enabled")
			if enabled == nil {
				enabled = settingsgroup.BoolOf(current, "enabled")
			}

			if port, have := settingsgroup.IntOf(want, "smtp_port"), settingsgroup.IntOf(current, "smtp_port"); port != nil && (have == nil || *port != *have) && enabled != nil && !*enabled {
				return kit.Problemf("DSM stores the SMTP port only while mail is enabled; set enabled = true to change it")
			}

			return nil
		},
		Send: func(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, secrets map[string]string) error {
			var password *string
			if p, ok := secrets["smtp_password_wo"]; ok {
				password = &p
			}

			return dsmnotification.SetMail(ctx, c, mailOf(changed), mailOf(current), password)
		},
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			if n := settingsgroup.IntOf(want, "smtp_port"); n != nil && (*n < 1 || *n > 65535) {
				diags.AddAttributeError(path.Root("smtp_port"), "Invalid port", "smtp_port must be from 1 to 65535.")
			}

			if s := settingsgroup.StringOf(want, "sender_email"); s != nil && *s != "" {
				if _, err := mail.ParseAddress(*s); err != nil {
					diags.AddAttributeError(path.Root("sender_email"), "Invalid e-mail address", "sender_email must be an e-mail address.")
				}
			}
		},
	})
}

func readMail(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
	m, err := dsmnotification.GetMail(ctx, c)
	if err != nil {
		return nil, err
	}

	v := settingsgroup.Values{}
	settingsgroup.BoolValue(v, "enabled", m.Enabled)
	settingsgroup.StringValue(v, "smtp_server", m.Server)
	settingsgroup.IntValue(v, "smtp_port", m.Port)
	settingsgroup.BoolValue(v, "smtp_tls", m.TLS)
	settingsgroup.BoolValue(v, "verify_certificate", m.VerifyCert)
	settingsgroup.BoolValue(v, "smtp_auth_enabled", m.AuthEnabled)
	settingsgroup.StringValue(v, "smtp_username", m.AuthUser)
	settingsgroup.StringValue(v, "sender_email", m.SenderEmail)
	settingsgroup.StringValue(v, "sender_name", m.SenderName)
	settingsgroup.StringValue(v, "subject_prefix", m.SubjectPrefix)
	settingsgroup.BoolValue(v, "send_welcome_mail", m.WelcomeMail)
	settingsgroup.BoolValue(v, "oauth", m.OAuth)

	return v, nil
}

func mailOf(v settingsgroup.Values) dsmnotification.Mail {
	return dsmnotification.Mail{
		Enabled:       settingsgroup.BoolOf(v, "enabled"),
		Server:        settingsgroup.StringOf(v, "smtp_server"),
		Port:          settingsgroup.IntOf(v, "smtp_port"),
		TLS:           settingsgroup.BoolOf(v, "smtp_tls"),
		VerifyCert:    settingsgroup.BoolOf(v, "verify_certificate"),
		AuthEnabled:   settingsgroup.BoolOf(v, "smtp_auth_enabled"),
		AuthUser:      settingsgroup.StringOf(v, "smtp_username"),
		SenderEmail:   settingsgroup.StringOf(v, "sender_email"),
		SenderName:    settingsgroup.StringOf(v, "sender_name"),
		SubjectPrefix: settingsgroup.StringOf(v, "subject_prefix"),
		WelcomeMail:   settingsgroup.BoolOf(v, "send_welcome_mail"),
	}
}

// NewNotificationVariablesResource returns the
// synology_notification_variables resource.
func NewNotificationVariablesResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "notification_variables",
		Group:       "notification_variables",
		Kind:        "notification variables",
		Description: "The values DSM puts into notification messages (Control Panel > Notification > Advanced > Variables).",
		Settings: []settingsgroup.Setting{
			{Name: "company_name", Kind: settingsgroup.String, Description: "The name messages use for this DSM or its owner (`%COMPANY_NAME%`)."},
			{Name: "url", Kind: settingsgroup.String, Description: "The address messages link to (`%HTTP_URL%`), such as `https://nas.example.com:5001`; empty for none."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			vars, err := dsmnotification.GetVariables(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.StringValue(v, "company_name", vars.CompanyName)
			settingsgroup.StringValue(v, "url", vars.URL)

			return v, nil
		},
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			return dsmnotification.SetVariables(ctx, c, dsmnotification.Variables{CompanyName: settingsgroup.StringOf(changed, "company_name"), URL: settingsgroup.StringOf(changed, "url")})
		},
	})
}

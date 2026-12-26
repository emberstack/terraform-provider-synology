package notification

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// SetMail writes the whole mail form: the fields of m that are set, the
// others from current. DSM answers CodeMailIncomplete to a set without the
// whole form, so a field neither has is an error, and nothing is sent. The
// authentication travels as smtp_auth only when m sets its flag or user, or
// password is not nil, completed from current; the password is sent only when
// given, and DSM keeps the stored one otherwise. OAuth is sent as current has
// it, which the provider only ever writes while it is off.
func SetMail(ctx context.Context, c *client.Client, m, current Mail, password *string) error {
	var missing []string

	p, info := client.Params{}, map[string]any{}

	formField(p, "enable_mail", m.Enabled, current.Enabled, &missing)
	formField(p, "enable_oauth", nil, current.OAuth, &missing)
	formField(p, "send_welcome_mail", m.WelcomeMail, current.WelcomeMail, &missing)
	formField(p, "sender_mail", m.SenderEmail, current.SenderEmail, &missing)
	formField(p, "sender_name", m.SenderName, current.SenderName, &missing)
	formField(p, "subject_prefix", m.SubjectPrefix, current.SubjectPrefix, &missing)
	formField(info, "server", m.Server, current.Server, &missing)
	formField(info, "port", m.Port, current.Port, &missing)
	formField(info, "ssl", m.TLS, current.TLS, &missing)
	formField(info, "verifyCert", m.VerifyCert, current.VerifyCert, &missing)

	p["smtp_info"] = info

	if m.AuthEnabled != nil || m.AuthUser != nil || password != nil {
		auth := map[string]any{}

		formField(auth, "enable", m.AuthEnabled, current.AuthEnabled, &missing)
		formField(auth, "user", m.AuthUser, current.AuthUser, &missing)

		if password != nil {
			auth["pass"] = *password
		}

		// A client.Secret cannot sit inside an object, so the object is
		// encoded here; the client never logs or records parameter values.
		raw, err := json.Marshal(auth)
		if err != nil {
			return &client.RequestError{API: apiMail, Method: MethodMailSet.Name, What: "smtp_auth cannot be encoded"}
		}

		p["smtp_auth"] = json.RawMessage(raw)
	}

	if len(missing) > 0 {
		return &client.RequestError{API: apiMail, Method: MethodMailSet.Name,
			What: "DSM wants the whole mail form, but its own settings lack " + strings.Join(missing, ", ")}
	}

	return c.Call(ctx, MethodMailSet, p, nil)
}

// formField puts a field into form: want, or, when it is nil, what DSM has now.
// Without either it adds key to missing.
func formField[T any](form map[string]any, key string, want, now *T, missing *[]string) {
	v := cmp.Or(want, now)
	if v == nil {
		*missing = append(*missing, key)
		return
	}

	form[key] = *v
}

// WebhookSpec is a webhook provider's configuration: a URL DSM calls with
// each notification.
type WebhookSpec struct {
	Name string
	// Type is "custom", "chat" or "teams" (Microsoft Teams).
	Type string
	// URL may carry a token; it is sent as a secret parameter.
	URL         client.Secret
	Method      string
	ContentType string
	// Headers are extra request headers, as "Name:value" lines; they may
	// carry tokens.
	Headers     []string
	Body        string
	TemplateID  int64
	Interval    int64
	Prefix      string
	DefaultLang bool
	// SSL is whether the URL is https.
	SSL bool
}

// webhookPort is the port DSM's form sends for a URL entered by hand.
const webhookPort = 0

// SentBody is the body a write of s sends, as DSM's form builds it: Body
// except for get, empty for get.
func (s WebhookSpec) SentBody() string {
	if s.Method == "get" {
		return ""
	}

	return s.Body
}

func (s WebhookSpec) params() client.Params {
	headers := ""
	if s.Method != "get" {
		headers = "Content-Type:" + s.ContentType + "\r"
	}

	for _, h := range s.Headers {
		headers += h + "\r"
	}

	return client.Params{
		"type":             s.Type,
		"port":             webhookPort,
		"template_id":      s.TemplateID,
		"interval":         s.Interval,
		"req_method":       s.Method,
		"req_header":       client.NewSecret(headers),
		"req_param":        s.SentBody(),
		"needssl":          s.SSL,
		"provider":         s.Name,
		"use_default_lang": s.DefaultLang,
		"prefix":           s.Prefix,
		"sepchar":          " ",
		"url":              s.URL,
	}
}

// HTTPS reports whether raw is an https URL.
func HTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https"
}

// CreateWebhook creates a webhook provider. Read the list to find its id.
func CreateWebhook(ctx context.Context, c *client.Client, s WebhookSpec) error {
	return c.Call(ctx, MethodWebhookCreate, s.params(), nil)
}

// SetWebhook rewrites the webhook provider with id.
func SetWebhook(ctx context.Context, c *client.Client, id int64, s WebhookSpec) error {
	p := s.params()
	p["profile_id"] = id

	return c.Call(ctx, MethodWebhookSet, p, nil)
}

// DeleteWebhook deletes the webhook provider with id.
func DeleteWebhook(ctx context.Context, c *client.Client, id int64) error {
	return c.Call(ctx, MethodWebhookDelete, client.Params{"profile_id": id}, nil)
}

// eventSettings lists every event of all, enabled when it is in enabled.
func eventSettings(all, enabled []string) []map[string]any {
	on := map[string]bool{}
	for _, tag := range enabled {
		on[tag] = true
	}

	out := make([]map[string]any, 0, len(all))
	for _, tag := range all {
		out = append(out, map[string]any{"tag": tag, "enabled": on[tag]})
	}

	return out
}

// CreateTemplate creates a rule template named name that sends the enabled
// events of all, and returns its id. The new template is registered with the
// write guard.
func CreateTemplate(ctx context.Context, c *client.Client, name string, all, enabled []string) (int64, error) {
	var o dsm.Object

	err := c.Call(ctx, MethodTemplateCreate, client.Params{"template_name": name, "settings": eventSettings(all, enabled)}, &o)
	if err != nil {
		return 0, err
	}

	id := o.Int("template_id")
	if id == nil {
		return 0, &client.UnexpectedReplyError{API: apiTemplate, Method: MethodTemplateCreate.Name, What: "the reply lacks template_id"}
	}

	c.SeeID(apiTemplate, strconv.FormatInt(*id, 10), name)

	return *id, nil
}

// SetTemplate renames the template with id and sets which events of all it
// sends.
func SetTemplate(ctx context.Context, c *client.Client, id int64, name string, all, enabled []string) error {
	return c.Call(ctx, MethodTemplateSet, client.Params{"template_id": id, "template_name": name, "settings": eventSettings(all, enabled)}, nil)
}

// DeleteTemplate deletes the template with id.
func DeleteTemplate(ctx context.Context, c *client.Client, id int64) error {
	return c.Call(ctx, MethodTemplateDelete, client.Params{"template_id": id}, nil)
}

// SetVariables writes the fields of v that are set; DSM keeps the other.
func SetVariables(ctx context.Context, c *client.Client, v Variables) error {
	p := client.Params{}

	if v.CompanyName != nil {
		p["company_name"] = *v.CompanyName
	}

	if v.URL != nil {
		p["http_url"] = *v.URL
	}

	return c.Call(ctx, MethodVariablesSet, p, nil)
}

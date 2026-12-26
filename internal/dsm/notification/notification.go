package notification

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Mail is e-mail delivery of notifications. A nil field is one DSM did not
// return, or, in a write, one it keeps.
type Mail struct {
	Enabled       *bool
	OAuth         *bool
	Server        *string
	Port          *int64
	TLS           *bool
	VerifyCert    *bool
	AuthEnabled   *bool
	AuthUser      *string
	SenderEmail   *string
	SenderName    *string
	SubjectPrefix *string
	WelcomeMail   *bool
}

// GetMail reads the mail settings. DSM never returns the SMTP password.
func GetMail(ctx context.Context, c *client.Client) (Mail, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodMailGet, client.Params{}, &o); err != nil {
		return Mail{}, err
	}

	var info, auth dsm.Object

	if raw, ok := o["smtp_info"]; ok {
		_ = json.Unmarshal(raw, &info)
	}

	if raw, ok := o["smtp_auth"]; ok {
		_ = json.Unmarshal(raw, &auth)
	}

	return Mail{
		Enabled:       o.Bool("enable_mail"),
		OAuth:         o.Bool("enable_oauth"),
		Server:        info.String("server"),
		Port:          info.Int("port"),
		TLS:           info.Bool("ssl"),
		VerifyCert:    info.Bool("verifyCert"),
		AuthEnabled:   auth.Bool("enable"),
		AuthUser:      auth.String("user"),
		SenderEmail:   o.String("sender_mail"),
		SenderName:    o.String("sender_name"),
		SubjectPrefix: o.String("subject_prefix"),
		WelcomeMail:   o.Bool("send_welcome_mail"),
	}, nil
}

// Webhook is one webhook provider: where DSM sends notifications. Its URL
// and headers may carry tokens and are not modelled. ID and Name are always
// set.
type Webhook struct {
	ID          int64
	Name        string
	Type        *string
	TemplateID  *int64
	Method      *string
	ContentType *string
	Interval    *int64
	Prefix      *string
	DefaultLang *bool
	// Body is the request body DSM sends (req_param), empty unless the
	// method is post. It may carry a token: never put it in a diagnostic.
	Body *string
}

// ListWebhooks returns every webhook provider, by id. The list must be as
// long as its count. Every webhook is registered with the write guard under
// its name.
func ListWebhooks(ctx context.Context, c *client.Client) ([]Webhook, error) {
	var top dsm.Object
	if err := c.Call(ctx, MethodWebhookList, client.Params{}, &top); err != nil {
		return nil, err
	}

	raw, ok := top["list"]
	if !ok {
		raw = json.RawMessage("null")
	}

	items, err := dsm.DecodeArray(MethodWebhookList, raw)
	if err != nil {
		return nil, err
	}

	if n := top.Int("count"); n == nil || *n != int64(len(items)) {
		return nil, &client.UnexpectedReplyError{API: apiWebhook, Method: MethodWebhookList.Name, What: "the webhook list is incomplete: its count differs from the items returned"}
	}

	hooks := make([]Webhook, 0, len(items))

	for _, o := range items {
		id, name := o.Int("profile_id"), o.String("target_name")
		if id == nil || name == nil {
			return nil, &client.UnexpectedReplyError{API: apiWebhook, Method: MethodWebhookList.Name, What: "a webhook lacks its profile_id or target_name"}
		}

		c.SeeID(apiWebhook, strconv.FormatInt(*id, 10), *name)

		var config dsm.Object
		if raw, ok := o["target_config"]; ok {
			_ = json.Unmarshal(raw, &config)
		}

		hooks = append(hooks, Webhook{
			ID:          *id,
			Name:        *name,
			Type:        config.String("type"),
			TemplateID:  o.Int("template_id"),
			Method:      config.String("req_method"),
			ContentType: contentType(config.String("req_header")),
			Interval:    config.Int("interval"),
			Prefix:      config.String("prefix"),
			DefaultLang: config.Bool("use_default_lang"),
			Body:        config.String("req_param"),
		})
	}

	slices.SortFunc(hooks, func(a, b Webhook) int { return int(a.ID - b.ID) })

	return hooks, nil
}

// contentType returns the Content-Type DSM's request headers name, or nil.
// Other headers may carry tokens and are never returned.
func contentType(headers *string) *string {
	if headers == nil {
		return nil
	}

	for _, line := range strings.Split(*headers, "\r") {
		name, value, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(name), "Content-Type") {
			v := strings.TrimSpace(value)
			return &v
		}
	}

	return nil
}

// FindWebhook returns the webhook with id, or found=false.
func FindWebhook(ctx context.Context, c *client.Client, id int64) (Webhook, bool, error) {
	hooks, err := ListWebhooks(ctx, c)
	if err != nil {
		return Webhook{}, false, err
	}

	i := slices.IndexFunc(hooks, func(h Webhook) bool { return h.ID == id })
	if i < 0 {
		return Webhook{}, false, nil
	}

	return hooks[i], true, nil
}

// Events returns the tag of every event DSM notifies of, sorted.
func Events(ctx context.Context, c *client.Client) ([]string, error) {
	var top dsm.Object
	if err := c.Call(ctx, MethodEventList, client.Params{}, &top); err != nil {
		return nil, err
	}

	raw, ok := top["All"]
	if !ok {
		raw = json.RawMessage("null")
	}

	items, err := dsm.DecodeArray(MethodEventList, raw)
	if err != nil {
		return nil, err
	}

	tags := make([]string, 0, len(items))

	for _, o := range items {
		tag := o.String("tag")
		if tag == nil || *tag == "" {
			return nil, &client.UnexpectedReplyError{API: apiEvents, Method: MethodEventList.Name, What: "an event lacks its tag"}
		}

		tags = append(tags, *tag)
	}

	slices.Sort(tags)

	return slices.Compact(tags), nil
}

// Template is a rule template: which events a notification channel sends.
// ID and Name are always set.
type Template struct {
	ID   int64
	Name string
	// BuiltIn is whether the template is one of DSM's own. The provider treats
	// both alike; the acceptance tests' sweep and the contract read it.
	BuiltIn bool
	// Enabled are the tags of the events it sends, sorted; only GetTemplate
	// fills it.
	Enabled []string
}

// ListTemplates returns every rule template, by id, without their events.
// Every template is registered with the write guard under its name.
func ListTemplates(ctx context.Context, c *client.Client) ([]Template, error) {
	var top dsm.Object
	if err := c.Call(ctx, MethodTemplateList, client.Params{}, &top); err != nil {
		return nil, err
	}

	raw, ok := top["templates"]
	if !ok {
		raw = json.RawMessage("null")
	}

	items, err := dsm.DecodeArray(MethodTemplateList, raw)
	if err != nil {
		return nil, err
	}

	out := make([]Template, 0, len(items))

	for _, o := range items {
		id, name := o.Int("template_id"), o.String("name")
		if id == nil || name == nil {
			return nil, &client.UnexpectedReplyError{API: apiTemplate, Method: MethodTemplateList.Name, What: "a template lacks its id or name"}
		}

		c.SeeID(apiTemplate, strconv.FormatInt(*id, 10), *name)

		var config dsm.Object
		if raw, ok := o["config"]; ok {
			_ = json.Unmarshal(raw, &config)
		}

		builtIn := config.Bool("is_default")
		out = append(out, Template{ID: *id, Name: *name, BuiltIn: (builtIn != nil && *builtIn) || *id <= TemplateCritical})
	}

	slices.SortFunc(out, func(a, b Template) int { return int(a.ID - b.ID) })

	return out, nil
}

// GetTemplate returns the template with id and its enabled events. A template
// DSM does not list is found=false.
func GetTemplate(ctx context.Context, c *client.Client, id int64) (Template, bool, error) {
	list, err := ListTemplates(ctx, c)
	if err != nil {
		return Template{}, false, err
	}

	i := slices.IndexFunc(list, func(t Template) bool { return t.ID == id })
	if i < 0 {
		return Template{}, false, nil
	}

	t := list[i]

	t.Enabled, err = TemplateEvents(ctx, c, id)
	if err != nil {
		return Template{}, false, err
	}

	return t, true, nil
}

// TemplateEvents returns the tags of the events the template with id sends,
// sorted.
func TemplateEvents(ctx context.Context, c *client.Client, id int64) ([]string, error) {
	var top dsm.Object
	if err := c.Call(ctx, MethodTemplateGet, client.Params{"template_id": id}, &top); err != nil {
		return nil, err
	}

	raw, ok := top["All"]
	if !ok {
		raw = json.RawMessage("null")
	}

	items, err := dsm.DecodeArray(MethodTemplateGet, raw)
	if err != nil {
		return nil, err
	}

	enabled := []string{}

	for _, o := range items {
		if tag, on := o.String("tag"), o.Bool("enabled"); tag != nil && on != nil && *on {
			enabled = append(enabled, *tag)
		}
	}

	slices.Sort(enabled)

	return slices.Compact(enabled), nil
}

// Variables are the values DSM puts into notification messages.
type Variables struct {
	CompanyName *string
	URL         *string
}

// GetVariables reads the message variables.
func GetVariables(ctx context.Context, c *client.Client) (Variables, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodVariablesGet, client.Params{}, &o); err != nil {
		return Variables{}, err
	}

	return Variables{CompanyName: o.String("company_name"), URL: o.String("http_url")}, nil
}

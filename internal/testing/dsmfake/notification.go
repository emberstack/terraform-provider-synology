package dsmfake

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Notifications: mail delivery (SYNO.Core.Notification.Mail.Conf), webhook
// providers (SYNO.Core.Notification.Push.Webhook.Provider), the events DSM
// notifies of and rule templates (SYNO.Core.Notification.Advance.*), and the
// message variables. Mail's password is kept apart and never answered. Mail
// set wants the whole form (4600 otherwise), and with mail disabled keeps the
// stored port and ignores the one sent, as DSM 7.4.1 does; a template create
// with a taken name answers 4732. A template set changes only the events it
// names, as on DSM 7.4.1 (DSM's own editor sends only the events whose flag
// changed), and ignores a tag DSM does not know, as DSM 7.4.1 does.

// fakeEvents are the event tags the fake knows.
var fakeEvents = []string{"AutoBlockAdd", "BackupTaskFailed", "DiskFull", "SystemBoot", "VolumeCrashed"}

type fakeWebhook struct {
	id         int64
	name       string
	templateID int64
	config     map[string]any
}

type fakeTemplate struct {
	id      int64
	name    string
	builtIn bool
	enabled map[string]bool
	// other are events the template holds that FilterSettings list does not
	// name, such as those of a package removed since: get answers them, and
	// set keeps them unless it names them. A test template on DSM never held
	// one, so this is a model, not a recording.
	other map[string]bool
}

type notificationState struct {
	mailPassword string
	webhooks     []*fakeWebhook
	templates    []*fakeTemplate
	nextHook     int64
	nextTemplate int64
}

var templateNames = map[int64]string{1: "All", 2: "Warning", 3: "Critical"}

func init() {
	addSettingsGroup("SYNO.Core.Notification.Mail.Conf", map[string]any{
		"enable_mail": false, "enable_oauth": false, "in_use": []any{}, "profiles": []any{}, "send_welcome_mail": false,
		"sender_mail": "", "sender_name": "", "subject_prefix": "",
		"smtp_auth": map[string]any{"enable": false, "user": ""},
		"smtp_info": map[string]any{"port": 25.0, "server": "", "ssl": false, "verifyCert": false},
	}, "enable_mail", "enable_oauth", "send_welcome_mail", "sender_mail", "sender_name", "subject_prefix", "smtp_auth", "smtp_info")
	addSettingsGroup("SYNO.Core.Notification.Advance.Variables", map[string]any{"company_name": "Synology", "http_url": ""}, "company_name", "http_url")

	register(map[string]API{
		"SYNO.Core.Notification.Mail.Conf":                       {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.Notification.Push.Webhook.Provider":           {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.Notification.Advance.FilterSettings":          {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.Notification.Advance.FilterSettings.Template": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Notification.Advance.Variables":               {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api, ok := strings.CutSuffix(key, "."+method)
		if !ok || !strings.HasPrefix(api, "SYNO.Core.Notification.") {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		switch api {
		case "SYNO.Core.Notification.Mail.Conf":
			f.mailConf(w, method, form)
		case "SYNO.Core.Notification.Push.Webhook.Provider":
			f.webhook(w, method, form)
		case "SYNO.Core.Notification.Advance.FilterSettings":
			if method != "list" {
				replyFail(w, 103)
				return true
			}

			events := make([]map[string]any, 0, len(fakeEvents))
			for _, tag := range fakeEvents {
				events = append(events, eventItem(tag))
			}

			replyOK(w, map[string]any{"All": events})
		case "SYNO.Core.Notification.Advance.FilterSettings.Template":
			f.template(w, method, form)
		default:
			f.serveSettings(w, api, method, form)
		}

		return true
	})
}

func eventItem(tag string) map[string]any {
	return map[string]any{
		"appid": "SYNO.SDS.AdminCenter.Application", "format": "mail", "group": "System", "level": "NOTIFICATION_INFO",
		"name": tag, "source": "dsm", "tag": tag, "title": tag, "warnPercent": 1,
	}
}

// notifications returns the notification state. Callers hold f.mu.
func (f *Fake) notifications() *notificationState {
	return familyState(f, "notification", func() *notificationState {
		s := &notificationState{nextHook: 1, nextTemplate: 4}
		for id := int64(1); id <= 3; id++ {
			s.templates = append(s.templates, &fakeTemplate{id: id, name: templateNames[id], builtIn: true, enabled: map[string]bool{}})
		}

		return s
	})
}

func (f *Fake) mailConf(w http.ResponseWriter, method string, form url.Values) {
	g := f.settingsGroupOf("SYNO.Core.Notification.Mail.Conf")
	s := f.notifications()

	if method != "set" {
		f.serveSettings(w, "SYNO.Core.Notification.Mail.Conf", method, form)
		return
	}

	for _, key := range []string{"enable_mail", "enable_oauth", "send_welcome_mail", "sender_mail", "sender_name", "subject_prefix", "smtp_info"} {
		if form.Get(key) == "" {
			replyFail(w, 4600)
			return
		}
	}

	info, _ := jsonValue[map[string]any](form, "smtp_info")
	if on, ok := jsonValue[bool](form, "enable_mail"); ok && !on && info != nil {
		stored, _ := g.values["smtp_info"].(map[string]any)
		info["port"] = stored["port"]

		encoded, _ := json.Marshal(info)
		form = cloneForm(form)
		form.Set("smtp_info", string(encoded))
	}

	// The password travels in smtp_auth and is kept apart.
	var pass *string

	if raw := form.Get("smtp_auth"); raw != "" {
		var auth map[string]any
		if json.Unmarshal([]byte(raw), &auth) != nil {
			replyFail(w, 120)
			return
		}

		if p, ok := auth["pass"].(string); ok {
			pass = &p
		}

		delete(auth, "pass")

		// DSM keeps no account while authentication is off.
		if on, _ := auth["enable"].(bool); !on {
			auth["user"] = ""
		}

		encoded, _ := json.Marshal(auth)
		form = cloneForm(form)
		form.Set("smtp_auth", string(encoded))
	}

	if f.settingsWrite(w, g, form) {
		if pass != nil {
			s.mailPassword = *pass
		}

		replyOK(w, nil)
	}
}

func cloneForm(form url.Values) url.Values {
	out := url.Values{}
	for k, v := range form {
		out[k] = append([]string{}, v...)
	}

	return out
}

// MailPassword reports whether DSM's SMTP password is want. It never
// returns the password.
func (f *Fake) MailPassword(want string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.notifications().mailPassword == want
}

var webhookKeys = []string{
	"type", "port", "template_id", "interval", "req_method", "req_header", "req_param", "needssl", "provider",
	"use_default_lang", "prefix", "sepchar", "url",
}

func (f *Fake) webhookReply(h *fakeWebhook) map[string]any {
	return map[string]any{
		"profile_id": h.id, "target_name": h.name, "target_type": "webhook", "target_config": h.config,
		"template_id": h.templateID, "template_name": templateNames[h.templateID],
	}
}

func (f *Fake) webhook(w http.ResponseWriter, method string, form url.Values) {
	s := f.notifications()

	readConfig := func() (map[string]any, bool) {
		config := map[string]any{}

		for _, key := range webhookKeys {
			var v any
			if json.Unmarshal([]byte(form.Get(key)), &v) != nil {
				return nil, false
			}

			// DSM lists the template beside the configuration, not in it.
			if key != "template_id" {
				config[key] = v
			}
		}

		return config, true
	}

	switch method {
	case "list":
		items := make([]map[string]any, 0, len(s.webhooks))
		for _, h := range s.webhooks {
			items = append(items, f.webhookReply(h))
		}

		replyOK(w, map[string]any{"count": len(items), "list": items})
	case "create", "set":
		config, ok := readConfig()
		if !ok {
			replyFail(w, 120)
			return
		}

		templateID, _ := jsonValue[int64](form, "template_id")
		name, _ := config["provider"].(string)

		id, _ := jsonValue[int64](form, "profile_id")
		if method == "create" {
			id = 0
		}

		if slices.ContainsFunc(s.webhooks, func(h *fakeWebhook) bool { return h.id != id && h.name == name }) {
			replyFail(w, 4682)
			return
		}

		if method == "create" {
			h := &fakeWebhook{id: s.nextHook, name: name, templateID: templateID, config: config}
			s.nextHook++
			s.webhooks = append(s.webhooks, h)
			replyOK(w, nil)

			return
		}

		i := slices.IndexFunc(s.webhooks, func(h *fakeWebhook) bool { return h.id == id })
		if i < 0 {
			replyFail(w, 120)
			return
		}

		s.webhooks[i] = &fakeWebhook{id: id, name: name, templateID: templateID, config: config}
		replyOK(w, nil)
	case "delete":
		id, _ := jsonValue[int64](form, "profile_id")
		s.webhooks = slices.DeleteFunc(s.webhooks, func(h *fakeWebhook) bool { return h.id == id })
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// WebhookConfig returns the configuration DSM holds for the webhook named
// name, as the provider sent it, or nil.
func (f *Fake) WebhookConfig(name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, h := range f.notifications().webhooks {
		if h.name == name {
			return cloneJSON(h.config)
		}
	}

	return nil
}

// RemoveWebhook deletes the webhook named name outside Terraform.
func (f *Fake) RemoveWebhook(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.notifications()
	s.webhooks = slices.DeleteFunc(s.webhooks, func(h *fakeWebhook) bool { return h.name == name })
}

func (f *Fake) template(w http.ResponseWriter, method string, form url.Values) {
	s := f.notifications()

	find := func() (*fakeTemplate, bool) {
		id, ok := jsonValue[int64](form, "template_id")
		if !ok {
			return nil, false
		}

		i := slices.IndexFunc(s.templates, func(t *fakeTemplate) bool { return t.id == id })
		if i < 0 {
			return nil, false
		}

		return s.templates[i], true
	}

	// applySettings applies the settings sent to t. A tag that is neither
	// one of DSM's events nor held by t refuses the request, or is ignored
	// with ignoreUnknown.
	applySettings := func(t *fakeTemplate, ignoreUnknown bool) bool {
		settings, ok := jsonValue[[]struct {
			Tag     string `json:"tag"`
			Enabled bool   `json:"enabled"`
		}](form, "settings")
		if !ok {
			return false
		}

		for _, e := range settings {
			switch _, held := t.other[e.Tag]; {
			case slices.Contains(fakeEvents, e.Tag):
				t.enabled[e.Tag] = e.Enabled
			case held:
				// DSM's editor sends back what Template get answers.
				t.other[e.Tag] = e.Enabled
			case !ignoreUnknown:
				return false
			}
		}

		return true
	}

	switch method {
	case "list":
		items := make([]map[string]any, 0, len(s.templates))
		for _, t := range s.templates {
			items = append(items, map[string]any{
				"template_id": t.id, "name": t.name, "used_by": []any{},
				"config": map[string]any{"default_enabled_rule_level": "", "default_type": "", "is_default": t.builtIn},
			})
		}

		replyOK(w, map[string]any{"templates": items})
	case "get":
		t, ok := find()
		if !ok {
			replyFail(w, 120)
			return
		}

		events := make([]map[string]any, 0, len(fakeEvents))
		for _, tag := range fakeEvents {
			e := eventItem(tag)
			e["enabled"] = t.builtIn || t.enabled[tag]
			events = append(events, e)
		}

		for _, tag := range slices.Sorted(maps.Keys(t.other)) {
			e := eventItem(tag)
			e["enabled"] = t.other[tag]
			events = append(events, e)
		}

		replyOK(w, map[string]any{"template_id": t.id, "template_name": t.name, "All": events})
	case "create":
		name, ok := jsonValue[string](form, "template_name")
		t := &fakeTemplate{id: s.nextTemplate, name: name, enabled: map[string]bool{}}

		// Unrecorded on DSM: refused.
		if !ok || name == "" || !applySettings(t, false) {
			replyFail(w, 120)
			return
		}

		if slices.ContainsFunc(s.templates, func(x *fakeTemplate) bool { return x.name == name }) {
			replyFail(w, 4732)
			return
		}

		s.nextTemplate++
		s.templates = append(s.templates, t)
		replyOK(w, map[string]any{"template_id": t.id})
	case "set":
		t, ok := find()
		name, okName := jsonValue[string](form, "template_name")

		if !ok || !okName || !applySettings(t, true) {
			replyFail(w, 120)
			return
		}

		if slices.ContainsFunc(s.templates, func(x *fakeTemplate) bool { return x != t && x.name == name }) {
			replyFail(w, 4732)
			return
		}

		t.name = name
		replyOK(w, nil)
	case "delete":
		t, ok := find()
		if !ok || t.builtIn {
			replyFail(w, 120)
			return
		}

		s.templates = slices.DeleteFunc(s.templates, func(x *fakeTemplate) bool { return x == t })
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// ChangeWebhookBody changes the request body of the webhook named name outside
// Terraform.
func (f *Fake) ChangeWebhookBody(name, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, h := range f.notifications().webhooks {
		if h.name == name {
			h.config["req_param"] = body
		}
	}
}

// RenameWebhook renames the webhook named name outside Terraform, keeping its
// id, as DSM does for a webhook renamed in its UI; a webhook created in the
// place of a deleted one under its id looks the same.
func (f *Fake) RenameWebhook(name, to string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, h := range f.notifications().webhooks {
		if h.name == name {
			h.name = to
			h.config["provider"] = to
		}
	}
}

// RenameTemplate renames the rule template named name outside Terraform,
// keeping its id.
func (f *Fake) RenameTemplate(name, to string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.notifications().templates {
		if t.name == name && !t.builtIn {
			t.name = to
		}
	}
}

// SetTemplateEvent turns an event of the rule template named name on or off
// outside Terraform. An event FilterSettings list does not name is kept apart,
// as one of a package removed since.
func (f *Fake) SetTemplateEvent(name, tag string, enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.notifications().templates {
		if t.name != name {
			continue
		}

		if slices.Contains(fakeEvents, tag) {
			t.enabled[tag] = enabled
			continue
		}

		if t.other == nil {
			t.other = map[string]bool{}
		}

		t.other[tag] = enabled
	}
}

// TemplateEvent reports whether the rule template named name holds the event
// tag, and whether it is on.
func (f *Fake) TemplateEvent(name, tag string) (enabled, held bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.notifications().templates {
		if t.name != name {
			continue
		}

		if on, ok := t.other[tag]; ok {
			return on, true
		}

		if slices.Contains(fakeEvents, tag) {
			return t.builtIn || t.enabled[tag], true
		}
	}

	return false, false
}

// RemoveTemplate deletes the rule template named name outside Terraform.
func (f *Fake) RemoveTemplate(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.notifications()
	s.templates = slices.DeleteFunc(s.templates, func(t *fakeTemplate) bool { return t.name == name && !t.builtIn })
}

// Package notification is Control Panel > Notification: e-mail delivery
// (SYNO.Core.Notification.Mail.Conf), webhooks
// (SYNO.Core.Notification.Push.Webhook.Provider), rule templates
// (SYNO.Core.Notification.Advance.FilterSettings.Template), the events they
// filter (SYNO.Core.Notification.Advance.FilterSettings) and the message
// variables (SYNO.Core.Notification.Advance.Variables).
package notification

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiMail      = "SYNO.Core.Notification.Mail.Conf"
	apiWebhook   = "SYNO.Core.Notification.Push.Webhook.Provider"
	apiEvents    = "SYNO.Core.Notification.Advance.FilterSettings"
	apiTemplate  = "SYNO.Core.Notification.Advance.FilterSettings.Template"
	apiVariables = "SYNO.Core.Notification.Advance.Variables"
)

// WebhooksLock is the key of the in-process lock a webhook create or rename
// holds from the list that shows the name is free to the list that confirms the
// write: a create is found by its name, so no two webhooks may take one name at
// once.
const WebhooksLock = apiWebhook

// Codes DSM answers.
const (
	// CodeMailIncomplete answers a Mail.Conf set that lacks part of the
	// form, such as one carrying only sender_name.
	CodeMailIncomplete = 4600
	// CodeWebhookExists answers a webhook create or set with a name another
	// webhook has.
	CodeWebhookExists = 4682
	// CodeTemplateExists answers a template create or set with a name
	// another template has.
	CodeTemplateExists = 4732
)

var (
	mailCodes     = map[int]string{CodeMailIncomplete: "DSM wants the whole mail form"}
	webhookCodes  = map[int]string{CodeWebhookExists: "a webhook with this name exists"}
	templateCodes = map[int]string{CodeTemplateExists: "a rule template with this name exists"}
)

// The ids of DSM's built-in rule templates.
const (
	TemplateAll      = 1
	TemplateWarning  = 2
	TemplateCritical = 3
)

// The methods.
//
// Mail.Conf get answers {enable_mail, enable_oauth, in_use, profiles,
// send_welcome_mail, sender_mail, sender_name, smtp_auth: {enable, user},
// smtp_info: {port, server, ssl, verifyCert}, subject_prefix}, never the
// password; set takes any of those keys and keeps the others, and smtp_auth
// carries pass. Its guard admits a test only an SMTP server in a
// documentation range, so a test can never deliver mail.
//
// Webhook list (v2) answers {count, list: [{profile_id, target_name,
// target_type, target_config, template_id, template_name}]}; create takes the
// provider's whole configuration with its name in provider, set the same with
// profile_id, delete profile_id. The URL, headers and body may carry tokens.
//
// FilterSettings list (v2) answers {All: [{tag, title, group, level, ...}]},
// every event DSM notifies of. Template list answers {templates:
// [{template_id, name, config, used_by}]}; get {template_id} answers
// {template_id, template_name, All: [{tag, enabled, ...}]}; create
// {template_name, settings: [{tag, enabled}]} answers {template_id}; set
// takes template_id with the same; delete template_id.
var (
	MethodMailGet = client.Method{API: apiMail, Name: "get", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodMailSet = client.Method{
		API: apiMail, Name: "set", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: mailCodes,
		Checks: []client.Check{{Param: "smtp_info", At: "server", Is: client.IsDocAddress, Optional: true}},
	}

	MethodWebhookList   = client.Method{API: apiWebhook, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodWebhookCreate = client.Method{
		API: apiWebhook, Name: "create", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: webhookCodes,
		Checks: []client.Check{{Param: "provider", Is: client.IsName}},
	}
	MethodWebhookSet = client.Method{
		API: apiWebhook, Name: "set", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: webhookCodes,
		Checks: []client.Check{{Param: "profile_id", Is: client.IsSeenID}, {Param: "provider", Is: client.IsName}},
	}
	MethodWebhookDelete = client.Method{
		API: apiWebhook, Name: "delete", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "profile_id", Is: client.IsSeenID}},
	}

	MethodEventList = client.Method{API: apiEvents, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}

	MethodTemplateList   = client.Method{API: apiTemplate, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodTemplateGet    = client.Method{API: apiTemplate, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodTemplateCreate = client.Method{
		API: apiTemplate, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: templateCodes,
		Checks: []client.Check{{Param: "template_name", Is: client.IsName}},
	}
	MethodTemplateSet = client.Method{
		API: apiTemplate, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: templateCodes,
		Checks: []client.Check{{Param: "template_id", Is: client.IsSeenID}, {Param: "template_name", Is: client.IsName}},
	}
	MethodTemplateDelete = client.Method{
		API: apiTemplate, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "template_id", Is: client.IsSeenID}},
	}

	MethodVariablesGet = client.Method{API: apiVariables, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodVariablesSet = client.Method{API: apiVariables, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodMailGet, MethodMailSet,
	MethodWebhookList, MethodWebhookCreate, MethodWebhookSet, MethodWebhookDelete,
	MethodEventList,
	MethodTemplateList, MethodTemplateGet, MethodTemplateCreate, MethodTemplateSet, MethodTemplateDelete,
	MethodVariablesGet, MethodVariablesSet,
}

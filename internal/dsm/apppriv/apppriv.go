package apppriv

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The entity types of the rules the provider manages.
const (
	TypeUser     = "user"
	TypeGroup    = "group"
	TypeEveryone = "everyone"
)

// AnyAddress is the address entry that stands for every client.
const AnyAddress = "0.0.0.0"

// App is one application whose privileges DSM manages.
type App struct {
	ID        string
	Name      string
	Local     bool
	SupportIP bool
}

// Apps returns every application, from a complete list.
func Apps(ctx context.Context, c *client.Client) ([]App, error) {
	var data json.RawMessage
	if err := c.Call(ctx, MethodAppList, client.Params{"offset": 0, "limit": -1}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodAppList, data, "applications")
	if err != nil {
		return nil, err
	}

	apps := make([]App, 0, len(items))
	for _, item := range items {
		id := item.String("app_id")
		if id == nil {
			return nil, &client.UnexpectedReplyError{API: MethodAppList.API, Method: MethodAppList.Name, What: "an application is listed without an app_id"}
		}

		app := App{ID: *id}
		if name := item.String("name"); name != nil {
			app.Name = *name
		}

		if ip := item.Bool("supportIP"); ip != nil {
			app.SupportIP = *ip
		}

		var grants []string
		if raw, ok := item["grant_type"]; ok && json.Unmarshal(raw, &grants) == nil {
			app.Local = slices.Contains(grants, "local")
		}

		apps = append(apps, app)
	}

	return apps, nil
}

// Rule is one principal's rule for one application.
type Rule struct {
	Type    string
	Name    string
	AppID   string
	AllowIP []string
	DenyIP  []string
}

// Access names a rule's effect: "allow" or "deny" for every client, or
// "custom" for rules that list addresses.
func (r Rule) Access() string {
	switch {
	case slices.Equal(r.AllowIP, []string{AnyAddress}) && len(r.DenyIP) == 0:
		return "allow"
	case slices.Equal(r.DenyIP, []string{AnyAddress}) && len(r.AllowIP) == 0:
		return "deny"
	default:
		return "custom"
	}
}

// Rules returns every rule of one application. The reply carries no total;
// the rules array must be there.
func Rules(ctx context.Context, c *client.Client, appID string) ([]Rule, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodRuleList, client.Params{"app_id": appID}, &data); err != nil {
		return nil, err
	}

	raw, ok := data["rules"]
	if !ok {
		return nil, &client.UnexpectedReplyError{API: MethodRuleList.API, Method: MethodRuleList.Name, What: "the reply has no rules array"}
	}

	items, err := dsm.DecodeArray(MethodRuleList, raw)
	if err != nil {
		return nil, err
	}

	rules := make([]Rule, 0, len(items))
	for _, item := range items {
		r, ok := decodeRule(item)
		if !ok || r.AppID != appID {
			return nil, &client.UnexpectedReplyError{API: MethodRuleList.API, Method: MethodRuleList.Name, What: "a rule lacks its principal, application or address lists"}
		}

		rules = append(rules, r)
	}

	return rules, nil
}

func decodeRule(item dsm.Object) (Rule, bool) {
	typ, name, app := item.String("entity_type"), item.String("entity_name"), item.String("app_id")
	if typ == nil || name == nil || app == nil {
		return Rule{}, false
	}

	r := Rule{Type: *typ, Name: *name, AppID: *app}
	for key, dst := range map[string]*[]string{"allow_ip": &r.AllowIP, "deny_ip": &r.DenyIP} {
		raw, ok := item[key]
		if !ok {
			return Rule{}, false
		}

		var list []string
		if err := json.Unmarshal(raw, &list); err != nil {
			return Rule{}, false
		}

		if list == nil {
			list = []string{}
		}

		*dst = list
	}

	return r, true
}

// SetRules writes rules; DSM keeps every rule they do not name.
func SetRules(ctx context.Context, c *client.Client, rules []Rule) error {
	out := make([]map[string]any, 0, len(rules))
	for _, r := range rules {
		allow, deny := r.AllowIP, r.DenyIP
		if allow == nil {
			allow = []string{}
		}

		if deny == nil {
			deny = []string{}
		}

		out = append(out, map[string]any{"entity_type": r.Type, "entity_name": r.Name, "app_id": r.AppID, "allow_ip": allow, "deny_ip": deny})
	}

	defer dsm.Serialize(c, ruleAPI)()

	return c.Call(ctx, MethodRuleSet, client.Params{"rules": out}, nil)
}

// DeleteRules removes the rules of these principals for their applications.
func DeleteRules(ctx context.Context, c *client.Client, rules []Rule) error {
	out := make([]map[string]any, 0, len(rules))
	for _, r := range rules {
		out = append(out, map[string]any{"entity_type": r.Type, "entity_name": r.Name, "app_id": r.AppID})
	}

	defer dsm.Serialize(c, ruleAPI)()

	return c.Call(ctx, MethodRuleDelete, client.Params{"rules": out}, nil)
}

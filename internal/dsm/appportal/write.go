package appportal

import (
	"context"
	"maps"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// entry renders r as DSM's entry, on top of base: the listed entry for an
// update, so keys the model does not hold survive, or nothing for a create.
func (r Rule) entry(base map[string]any) map[string]any {
	e := cloneRaw(base)

	frontend := object(e["frontend"])
	if frontend == nil {
		frontend = map[string]any{}
	}

	https := object(frontend["https"])
	if https == nil {
		https = map[string]any{}
	}

	https["hsts"] = r.HSTS
	frontend["https"] = https
	frontend["protocol"] = r.Source.Protocol
	frontend["port"] = r.Source.Port
	frontend["fqdn"] = hostValue(r.Source.Host)
	frontend["acl"] = hostValue(r.Profile)

	backend := object(e["backend"])
	if backend == nil {
		backend = map[string]any{}
	}

	backend["protocol"] = r.Destination.Protocol
	backend["port"] = r.Destination.Port
	backend["fqdn"] = hostValue(r.Destination.Host)

	headers := make([]map[string]any, 0, len(r.Headers))
	for _, h := range r.Headers {
		headers = append(headers, map[string]any{"name": h.Name, "value": h.Value})
	}

	e["description"] = r.Description
	e["frontend"] = frontend
	e["backend"] = backend
	e["customize_headers"] = headers
	e["proxy_connect_timeout"] = r.ConnectTimeout
	e["proxy_read_timeout"] = r.ReadTimeout
	e["proxy_send_timeout"] = r.SendTimeout
	e["proxy_http_version"] = r.HTTPVersion
	e["proxy_intercept_errors"] = r.InterceptErrors

	if r.UUID != "" {
		e["UUID"] = r.UUID
	} else {
		delete(e, "UUID")
	}

	return e
}

func hostValue(p *string) any {
	if p == nil {
		return nil
	}

	return *p
}

// LockRuleSet holds, until the returned function is called, the in-process
// lock that keeps reverse proxy rules' descriptions unique, which DSM does
// not: a caller holds it from its check for another rule with the same
// description or source until it has read its own create or update back.
// The writes take their own, inner lock, so they may be called while it is
// held.
func LockRuleSet(c *client.Client) func() {
	return dsm.Serialize(c, rpAPI+"/descriptions")
}

// CreateRule creates r; DSM answers no data. Find the rule by its source,
// which DSM keeps unique, to learn its UUID.
func CreateRule(ctx context.Context, c *client.Client, r Rule) error {
	defer dsm.Serialize(c, rpAPI)()

	r.UUID = ""

	return c.Call(ctx, MethodRuleCreate, client.Params{"entry": r.entry(nil)}, nil)
}

// UpdateRule writes r over current, the rule as DSM lists it, keeping keys
// the model does not hold.
func UpdateRule(ctx context.Context, c *client.Client, current, r Rule) error {
	defer dsm.Serialize(c, rpAPI)()

	r.UUID = current.UUID

	return c.Call(ctx, MethodRuleUpdate, client.Params{"entry": r.entry(current.raw)}, nil)
}

// DeleteRule deletes the rule uuid. DSM answers success for an unknown one.
func DeleteRule(ctx context.Context, c *client.Client, uuid string) error {
	defer dsm.Serialize(c, rpAPI)()

	return c.Call(ctx, MethodRuleDelete, client.Params{"uuids": []string{uuid}}, nil)
}

func (p Profile) entry() map[string]any {
	rules := make([]map[string]any, 0, len(p.Rules))
	for _, r := range p.Rules {
		rules = append(rules, map[string]any{"address": r.Address, "access": r.Allow})
	}

	e := map[string]any{"name": p.Name, "rules": rules}
	if p.UUID != "" {
		e["UUID"] = p.UUID
	}

	return e
}

// CreateProfile creates p; DSM answers no data and refuses a taken name with
// CodeProfileRefused, so the name finds it.
func CreateProfile(ctx context.Context, c *client.Client, p Profile) error {
	defer dsm.Serialize(c, aclAPI)()

	p.UUID = ""

	return c.Call(ctx, MethodProfileCreate, client.Params{"entry": p.entry()}, nil)
}

// UpdateProfile replaces the name and rules of the profile p.UUID.
func UpdateProfile(ctx context.Context, c *client.Client, p Profile) error {
	defer dsm.Serialize(c, aclAPI)()

	return c.Call(ctx, MethodProfileUpdate, client.Params{"entry": p.entry()}, nil)
}

// DeleteProfile deletes the profile uuid. DSM deletes a profile rules still
// refer to, and answers success for an unknown one.
func DeleteProfile(ctx context.Context, c *client.Client, uuid string) error {
	defer dsm.Serialize(c, aclAPI)()

	return c.Call(ctx, MethodProfileDelete, client.Params{"uuids": []string{uuid}}, nil)
}

// SetAlias writes app's object back with alias, nil to clear it, as the
// login portal editor does: every key get answered, acl and fqdn null when
// unset, and an empty alias as null.
func SetAlias(ctx context.Context, c *client.Client, app Application, alias *string) error {
	defer dsm.Serialize(c, portalAPI)()

	p := client.Params{"acl": nil, "fqdn": nil}
	maps.Copy(p, client.Params(app.raw))
	p["alias"] = hostValue(alias)

	return c.Call(ctx, MethodPortalSet, p, nil)
}

// SetOptions writes the login portal options.
func SetOptions(ctx context.Context, c *client.Client, showTitleBar bool) error {
	defer dsm.Serialize(c, configAPI)()

	return c.Call(ctx, MethodConfigSet, client.Params{"show_titlebar": showTitleBar}, nil)
}

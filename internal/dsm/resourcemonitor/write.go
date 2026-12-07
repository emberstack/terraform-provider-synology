package resourcemonitor

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// SetSettings writes Resource Monitor's settings.
func SetSettings(ctx context.Context, c *client.Client, historyEnabled bool) error {
	return c.Call(ctx, MethodSettingSet, client.Params{"enable_history": historyEnabled}, nil)
}

// RuleSpec is what a rule watches and when it alarms.
type RuleSpec struct {
	Type      int64
	Service   string
	Resource  int64
	Threshold int64
	Severity  int64
	Enabled   bool
}

func (s RuleSpec) params() client.Params {
	return client.Params{
		"type":      s.Type,
		"service":   s.Service,
		"resource":  s.Resource,
		"threshold": s.Threshold,
		"severity":  s.Severity,
		"enable":    s.Enabled,
	}
}

// CreateRule creates a rule. DSM answers CodeRuleExists when a rule for the
// same resource and severity exists, and names the new rule nowhere: read the
// list to find it.
func CreateRule(ctx context.Context, c *client.Client, spec RuleSpec) error {
	return c.Call(ctx, MethodRuleSet, spec.params(), nil)
}

// UpdateRule changes the threshold and the enabled flag of the rule with id.
// spec's type, service, resource and severity must be the rule's: they make
// up its id.
func UpdateRule(ctx context.Context, c *client.Client, id string, spec RuleSpec) error {
	p := spec.params()
	p["id"] = id

	return c.Call(ctx, MethodRuleSet, p, nil)
}

// DeleteRules deletes the rules with these ids.
func DeleteRules(ctx context.Context, c *client.Client, ids ...string) error {
	return c.Call(ctx, MethodRuleDelete, client.Params{"id_list": ids}, nil)
}

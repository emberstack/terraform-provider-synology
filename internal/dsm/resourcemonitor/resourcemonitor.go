package resourcemonitor

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Settings is Resource Monitor's setting group.
type Settings struct {
	// HistoryEnabled keeps usage history.
	HistoryEnabled *bool
}

// GetSettings reads Resource Monitor's settings.
func GetSettings(ctx context.Context, c *client.Client) (Settings, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodSettingGet, client.Params{}, &o); err != nil {
		return Settings{}, err
	}

	return Settings{HistoryEnabled: o.Bool("enable_history")}, nil
}

// The rule types DSM knows. The provider manages system rules only.
const (
	TypeSystem   = 0
	TypeService  = 1
	TypeISCSILUN = 2
	TypeVolume   = 3
	TypeInternal = 4
)

// ServiceGeneral is the service of every system rule.
const ServiceGeneral = "general"

// The severities of a rule.
const (
	SeverityWarning  = 0
	SeverityCritical = 1
)

// Rule is one alarm rule. ID is always set.
type Rule struct {
	ID        string
	Type      *int64
	Service   *string
	Name      *string
	Resource  *int64
	Threshold *int64
	Severity  *int64
	Enabled   *bool
}

// Same reports whether r has the given type, service, resource and
// severity: DSM keeps one rule for each (CodeRuleExists).
func (r Rule) Same(spec RuleSpec) bool {
	eq := func(p *int64, v int64) bool { return p != nil && *p == v }

	return eq(r.Type, spec.Type) && eq(r.Resource, spec.Resource) && eq(r.Severity, spec.Severity) &&
		r.Service != nil && *r.Service == spec.Service
}

// ListRules returns every alarm rule, by id. The list must be complete: its
// length equals its total.
func ListRules(ctx context.Context, c *client.Client) ([]Rule, error) {
	var data json.RawMessage
	if err := c.Call(ctx, MethodRuleList, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodRuleList, data, "rules")
	if err != nil {
		return nil, err
	}

	rules := make([]Rule, 0, len(items))
	for _, o := range items {
		id := o.String("id")
		if id == nil || *id == "" {
			return nil, &client.UnexpectedReplyError{API: apiRule, Method: MethodRuleList.Name, What: "a rule lacks its id"}
		}

		rules = append(rules, Rule{
			ID:        *id,
			Type:      o.Int("type"),
			Service:   o.String("service"),
			Name:      o.String("name"),
			Resource:  o.Int("resource"),
			Threshold: o.Int("threshold"),
			Severity:  o.Int("severity"),
			Enabled:   o.Bool("enable"),
		})
	}

	slices.SortFunc(rules, func(a, b Rule) int { return strings.Compare(a.ID, b.ID) })

	return rules, nil
}

// FindRule returns the rule with id, or found=false.
func FindRule(ctx context.Context, c *client.Client, id string) (Rule, bool, error) {
	rules, err := ListRules(ctx, c)
	if err != nil {
		return Rule{}, false, err
	}

	for _, r := range rules {
		if r.ID == id {
			return r, true, nil
		}
	}

	return Rule{}, false, nil
}

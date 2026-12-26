package apppriv

import (
	"context"
	"maps"
	"slices"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// principalKey names a local user or group, or everyone, and so its rule.
type principalKey struct{ typ, name string }

// everyoneKey is the everyone rule's, the application's default privilege.
var everyoneKey = principalKey{dsmapppriv.TypeEveryone, dsmapppriv.TypeEveryone}

// path is where the configuration holds the principal's rule.
func (k principalKey) path() path.Path {
	if k == everyoneKey {
		return path.Root("everyone")
	}

	return path.Root(k.typ + "s").AtMapKey(k.name)
}

// policy is the rules of local users and groups, and of everyone, for one
// application, by principal. It is authoritative for users and groups only: a
// policy without the everyone rule says nothing of it.
type policy map[principalKey]dsmapppriv.Rule

// readPolicy reads the rules of local users and groups and the everyone rule,
// which DSM need not have; directory accounts' rules are left out.
func readPolicy(ctx context.Context, c *client.Client, app string) (policy, error) {
	rules, err := dsmapppriv.Rules(ctx, c, app)
	if err != nil {
		return nil, err
	}

	p := policy{}
	for _, r := range rules {
		switch r.Type {
		case dsmapppriv.TypeUser, dsmapppriv.TypeGroup:
			p[principalKey{r.Type, r.Name}] = r
		case dsmapppriv.TypeEveryone:
			p[everyoneKey] = r
		}
	}

	return p, nil
}

// withoutEveryone returns p without the everyone rule.
func (p policy) withoutEveryone() policy {
	out := maps.Clone(p)
	delete(out, everyoneKey)

	return out
}

// withEveryoneOf returns p with q's everyone rule, or without one when q has
// none.
func (p policy) withEveryoneOf(q policy) policy {
	out := p.withoutEveryone()
	if r, ok := q[everyoneKey]; ok {
		out[everyoneKey] = r
	}

	return out
}

func sameRule(a, b dsmapppriv.Rule) bool {
	sorted := func(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }

	return a.Type == b.Type && a.Name == b.Name && slices.Equal(sorted(a.AllowIP), sorted(b.AllowIP)) && slices.Equal(sorted(a.DenyIP), sorted(b.DenyIP))
}

func (p policy) equal(q policy) bool {
	if len(p) != len(q) {
		return false
	}

	for k, r := range p {
		if other, ok := q[k]; !ok || !sameRule(r, other) {
			return false
		}
	}

	return true
}

// policyFromModel builds the policy a plan or state describes, with the everyone
// rule when the model holds one.
func policyFromModel(ctx context.Context, m appPrivilegesResourceModel, diags *diag.Diagnostics) policy {
	app := m.AppID.ValueString()
	p := policy{}

	for _, rules := range m.ruleMaps() {
		if rules.values.IsNull() {
			continue
		}

		var entries map[string]ruleModel
		diags.Append(rules.values.ElementsAs(ctx, &entries, false)...)

		for name, rule := range entries {
			k := principalKey{rules.typ, name}
			p[k] = ruleFromModel(ctx, k, app, rule, diags)
		}
	}

	if kit.Known(m.Everyone) {
		var rule ruleModel
		diags.Append(m.Everyone.As(ctx, &rule, basetypes.ObjectAsOptions{})...)
		p[everyoneKey] = ruleFromModel(ctx, everyoneKey, app, rule, diags)
	}

	return p
}

// ruleFromModel builds the rule a model describes for the principal k.
func ruleFromModel(ctx context.Context, k principalKey, app string, rule ruleModel, diags *diag.Diagnostics) dsmapppriv.Rule {
	r := dsmapppriv.Rule{Type: k.typ, Name: k.name, AppID: app, AllowIP: []string{}, DenyIP: []string{}}

	switch rule.Access.ValueString() {
	case dsmapppriv.AccessAllow:
		r.AllowIP = []string{dsmapppriv.AnyAddress}
	case dsmapppriv.AccessDeny:
		r.DenyIP = []string{dsmapppriv.AnyAddress}
	default:
		r.AllowIP, r.DenyIP = kit.SetStrings(ctx, rule.AllowIPs, diags), kit.SetStrings(ctx, rule.DenyIPs, diags)
	}

	return r
}

func sortedKeys(p policy) []principalKey {
	keys := make([]principalKey, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].typ != keys[j].typ {
			return keys[i].typ < keys[j].typ
		}

		return keys[i].name < keys[j].name
	})

	return keys
}

// step is one call of a policy change.
type step struct {
	send  func(context.Context, *client.Client, []dsmapppriv.Rule) error
	rules []dsmapppriv.Rule
	// after is the policy once DSM did it.
	after policy
}

// setEveryone writes rules, which is the everyone rule alone.
func setEveryone(ctx context.Context, c *client.Client, rules []dsmapppriv.Rule) error {
	return dsmapppriv.SetEveryone(ctx, c, rules[0].AppID, rules[0].AllowIP, rules[0].DenyIP)
}

// stepsTo returns the calls that turn p into want. Rules that deny or restrict
// go first, removals next, and rules that allow from everywhere last, so no
// principal holds more access between the calls than either policy grants. For
// the same reason the everyone rule, which is a call of its own, goes before all
// others when it denies everyone or stops allowing everyone, and after them
// otherwise. An everyone rule only p has stays.
func (p policy) stepsTo(want policy) []step {
	var tighten, restrict, remove, allow, loosen []dsmapppriv.Rule

	for _, k := range sortedKeys(want) {
		rule := want[k]

		old, had := p[k]
		if had && sameRule(old, rule) {
			continue
		}

		switch {
		case k == everyoneKey && (rule.Access() == dsmapppriv.AccessDeny || (had && old.Access() == dsmapppriv.AccessAllow)):
			tighten = append(tighten, rule)
		case k == everyoneKey:
			loosen = append(loosen, rule)
		case rule.Access() == dsmapppriv.AccessAllow:
			allow = append(allow, rule)
		default:
			restrict = append(restrict, rule)
		}
	}

	for _, k := range sortedKeys(p) {
		if _, ok := want[k]; !ok && k != everyoneKey {
			remove = append(remove, p[k])
		}
	}

	var steps []step

	now := maps.Clone(p)

	for _, s := range []step{
		{send: setEveryone, rules: tighten},
		{send: dsmapppriv.SetRules, rules: restrict},
		{send: dsmapppriv.DeleteRules, rules: remove},
		{send: dsmapppriv.SetRules, rules: allow},
		{send: setEveryone, rules: loosen},
	} {
		if len(s.rules) == 0 {
			continue
		}

		for _, r := range s.rules {
			k := principalKey{r.Type, r.Name}
			if rule, ok := want[k]; ok {
				now[k] = rule
			} else {
				delete(now, k)
			}
		}

		s.after = maps.Clone(now)
		steps = append(steps, s)
	}

	return steps
}

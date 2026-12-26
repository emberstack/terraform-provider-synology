package apppriv

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

func (r *appPrivilegesResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config appPrivilegesResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, m := range config.ruleMaps() {
		rules := knownRules(ctx, m.values, &resp.Diagnostics)

		for _, name := range slices.Sorted(maps.Keys(rules)) {
			resp.Diagnostics.Append(validateRule(principalKey{m.typ, name}.path(), rules[name])...)
		}
	}

	if rule, ok := knownRule(ctx, config.Everyone, &resp.Diagnostics); ok {
		resp.Diagnostics.Append(validateRule(everyoneKey.path(), rule)...)
	}
}

// knownRules reads the rules of a map whose rule objects are known; an
// unknown or null map, or an unknown rule, is left out.
func knownRules(ctx context.Context, m types.Map, diags *diag.Diagnostics) map[string]ruleModel {
	out := map[string]ruleModel{}
	if !kit.Known(m) {
		return out
	}

	for name, e := range m.Elements() {
		if rule, ok := knownRule(ctx, e, diags); ok {
			out[name] = rule
		}
	}

	return out
}

// knownRule reads a rule object, and false for one that is null or unknown.
func knownRule(ctx context.Context, v attr.Value, diags *diag.Diagnostics) (ruleModel, bool) {
	var rule ruleModel

	obj, ok := v.(types.Object)
	if !ok || !kit.Known(obj) {
		return rule, false
	}

	diags.Append(obj.As(ctx, &rule, basetypes.ObjectAsOptions{})...)

	return rule, true
}

func validateRule(at path.Path, rule ruleModel) diag.Diagnostics {
	var diags diag.Diagnostics

	allow, allowKnown := knownSetStrings(rule.AllowIPs)
	deny, denyKnown := knownSetStrings(rule.DenyIPs)

	// Each check needs the whole rule.
	if rule.Access.IsUnknown() || !allowKnown || !denyKnown {
		return diags
	}

	switch rule.Access.ValueString() {
	case dsmapppriv.AccessAllow, dsmapppriv.AccessDeny:
		if !rule.AllowIPs.IsNull() || !rule.DenyIPs.IsNull() {
			diags.AddAttributeError(at, "Addresses without custom access", "allow_ips and deny_ips are only for access = \"custom\".")
		}
	case dsmapppriv.AccessCustom:
		if (!rule.AllowIPs.IsNull() && len(allow) == 0) || (!rule.DenyIPs.IsNull() && len(deny) == 0) {
			diags.AddAttributeError(at, "Empty address list", "Leave out allow_ips or deny_ips instead of setting it to an empty set.")
		}

		if len(allow)+len(deny) == 0 {
			// DSM refuses such a rule (3405).
			diags.AddAttributeError(at, "Custom access without addresses", "access = \"custom\" needs at least one entry in allow_ips or deny_ips.")
		}

		if r := (dsmapppriv.Rule{AllowIP: allow, DenyIP: deny}); r.Access() != dsmapppriv.AccessCustom {
			diags.AddAttributeError(at, "Custom access that is "+r.Access(), fmt.Sprintf("These addresses mean %q for every address; write access = %q.", r.Access(), r.Access()))
		}

		for _, a := range append(slices.Clone(allow), deny...) {
			switch form, ok := canonicalAddress(a); {
			case !ok:
				diags.AddAttributeError(at, "Invalid address",
					fmt.Sprintf("%q is not an IPv4 address, an IPv4 network with a dotted mask or a prefix length, an IPv6 address or an IPv6 network with a prefix length.", a))
			case form != a:
				diags.AddAttributeError(at, "Address not in the form DSM stores",
					fmt.Sprintf("DSM stores %q as %q, so the plan would never match it; write %q.", a, form, form))
			}
		}
	default:
		diags.AddAttributeError(at.AtName("access"), "Invalid access", fmt.Sprintf("access must be allow, deny or custom; got %q.", rule.Access.ValueString()))
	}

	return diags
}

// knownSetStrings reads a set of strings that may not be known yet: nothing for
// a null set, and false while the set or one of its elements is unknown.
func knownSetStrings(s types.Set) ([]string, bool) {
	if s.IsUnknown() {
		return nil, false
	}

	var out []string

	for _, e := range s.Elements() {
		v, ok := e.(types.String)
		if !ok || v.IsUnknown() {
			return nil, false
		}

		out = append(out, v.ValueString())
	}

	return out, true
}

package container

import (
	"context"
	"net/netip"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// stringSet is a set of strings as Terraform holds it.
func stringSet(values []string) types.Set {
	elements := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elements = append(elements, types.StringValue(v))
	}

	return types.SetValueMust(types.StringType, elements)
}

// setStrings returns a known set's strings, sorted.
func setStrings(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	out := []string{}
	if s.IsNull() || s.IsUnknown() {
		return out
	}

	diags.Append(s.ElementsAs(ctx, &out, false)...)
	slices.Sort(out)

	return out
}

// stringList is a list of strings as Terraform holds it.
func stringList(values []string) types.List {
	elements := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elements = append(elements, types.StringValue(v))
	}

	return types.ListValueMust(types.StringType, elements)
}

// orNull is v, or null when v is empty: DSM reports an unset value as "".
func orNull(v string) types.String {
	if v == "" {
		return types.StringNull()
	}

	return types.StringValue(v)
}

// cidr parses an IPv4 or IPv6 prefix that is its own network address.
func cidr(v string, v4 bool) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(v)

	return p, err == nil && p.Addr().Is4() == v4 && !p.Addr().Is4In6() && p.Masked() == p
}

// address parses an IPv4 or IPv6 address.
func address(v string, v4 bool) (netip.Addr, bool) {
	a, err := netip.ParseAddr(v)

	return a, err == nil && a.Is4() == v4 && a.Zone() == ""
}

// within reports whether every address of inner lies in outer.
func within(inner, outer netip.Prefix) bool {
	return inner.Bits() >= outer.Bits() && outer.Contains(inner.Addr())
}

// union returns the strings in a or b, sorted, each once.
func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)

	return slices.Compact(out)
}

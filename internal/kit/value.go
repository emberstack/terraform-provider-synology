package kit

import (
	"context"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Known reports whether v holds a value: neither null nor unknown.
func Known(v interface {
	IsNull() bool
	IsUnknown() bool
},
) bool {
	return !v.IsNull() && !v.IsUnknown()
}

// BoolPtr returns v's value, or nil while it is null or unknown. The
// framework's ValueBoolPointer is false for an unknown value.
func BoolPtr(v types.Bool) *bool {
	if !Known(v) {
		return nil
	}

	return v.ValueBoolPointer()
}

// Int64Ptr returns v's value, or nil while it is null or unknown.
func Int64Ptr(v types.Int64) *int64 {
	if !Known(v) {
		return nil
	}

	return v.ValueInt64Pointer()
}

// StringPtr returns v's value, or nil while it is null or unknown.
func StringPtr(v types.String) *string {
	if !Known(v) {
		return nil
	}

	return v.ValueStringPointer()
}

// Differs reports whether have does not show want; a nil want, a setting the
// configuration leaves unset, never differs.
func Differs[T comparable](want, have *T) bool {
	return want != nil && (have == nil || *have != *want)
}

// EpochTime shows DSM's epoch seconds as RFC 3339 in UTC, and as null when DSM
// reports none: absent or 0.
func EpochTime(seconds *int64) types.String {
	if seconds == nil || *seconds <= 0 {
		return types.StringNull()
	}

	return types.StringValue(time.Unix(*seconds, 0).UTC().Format(time.RFC3339))
}

// SetStrings returns the strings of a known set, sorted; for a set that is null,
// unknown or holds an unknown element it returns an empty list, not nil. An
// empty list therefore says nothing about a set that may not be known yet: ask
// Known, or check at apply.
func SetStrings(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	out := []string{}
	if !Known(s) {
		return out
	}

	for _, e := range s.Elements() {
		if e.IsUnknown() {
			return out
		}
	}

	diags.Append(s.ElementsAs(ctx, &out, false)...)
	slices.Sort(out)

	return out
}

// StringSet returns values as a set.
func StringSet(values []string) types.Set {
	elements := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elements = append(elements, types.StringValue(v))
	}

	return types.SetValueMust(types.StringType, elements)
}

// SecretRotates reports whether a write-only value is to be sent again: its
// planned version is known and not the one in state.
func SecretRotates(plan, state types.Int64) bool {
	return Known(plan) && !plan.Equal(state)
}

// SecretMissing reports a write-only value that is null or known to be empty.
// An unknown one is left to apply time.
func SecretMissing(v types.String) bool {
	return v.IsNull() || (!v.IsUnknown() && v.ValueString() == "")
}

// CheckSecretVersion reports a write-only value configured without its version,
// or the version without the value: the value is sent only when its version
// changes. The version's attribute is name_version. An unknown value or version
// decides nothing: Terraform validates again once it is known.
func CheckSecretVersion(name string, value types.String, version types.Int64, diags *diag.Diagnostics) {
	versionName := name + "_version"

	switch {
	case Known(value) && version.IsNull():
		diags.AddAttributeError(path.Root(versionName), "Missing "+versionName,
			"Set "+versionName+" together with "+name+", and change it whenever the value should be sent again.")
	case value.IsNull() && Known(version):
		diags.AddAttributeError(path.Root(versionName), versionName+" without "+name,
			versionName+" only means something together with "+name+".")
	}
}

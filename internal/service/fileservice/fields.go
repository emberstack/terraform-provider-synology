package fileservice

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Constructors of the common kinds of field: a DSM key read and written as a
// bool, an integer, a string or a named enum. A read-only field (ro*) is
// Computed only and never written. Every one belongs to the resource's first
// part; a field of another part sets partIndex itself.

func boolAttr(desc string, managed bool) schema.BoolAttribute {
	return schema.BoolAttribute{Description: desc, Optional: managed, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}}
}

func int64Attr(desc string, managed bool) schema.Int64Attribute {
	return schema.Int64Attribute{Description: desc, Optional: managed, Computed: true, PlanModifiers: []planmodifier.Int64{kit.KeepUnset()}}
}

func stringAttr(desc string, managed bool) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Optional: managed, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}}
}

// lenient makes a decoder that cannot fail of one that reads what DSM does
// not answer as null.
func lenient(decode func(dsm.Object) attr.Value) func(dsm.Object) (attr.Value, error) {
	return func(o dsm.Object) (attr.Value, error) { return decode(o), nil }
}

func decodeBool(key string) func(dsm.Object) (attr.Value, error) {
	return lenient(func(o dsm.Object) attr.Value { return types.BoolPointerValue(o.Bool(key)) })
}

func decodeInt(key string) func(dsm.Object) (attr.Value, error) {
	return lenient(func(o dsm.Object) attr.Value { return types.Int64PointerValue(o.Int(key)) })
}

func decodeString(key string) func(dsm.Object) (attr.Value, error) {
	return lenient(func(o dsm.Object) attr.Value { return types.StringPointerValue(o.String(key)) })
}

func boolField(name, key, desc string) field {
	return field{
		name: name, attr: boolAttr(desc, true), decode: decodeBool(key),
		encode: func(v attr.Value, _ values) map[string]any { return map[string]any{key: v.(types.Bool).ValueBool()} },
	}
}

func roBool(name, key, desc string) field {
	return field{name: name, attr: boolAttr(desc, false), decode: decodeBool(key)}
}

func intField(name, key, desc string, check func(int64) string) field {
	return field{
		name: name, attr: int64Attr(desc, true), decode: decodeInt(key),
		encode: func(v attr.Value, _ values) map[string]any { return map[string]any{key: v.(types.Int64).ValueInt64()} },
		check:  func(v attr.Value) string { return check(v.(types.Int64).ValueInt64()) },
	}
}

func roInt(name, key, desc string) field {
	return field{name: name, attr: int64Attr(desc, false), decode: decodeInt(key)}
}

func stringField(name, key, desc string, check func(string) string) field {
	return field{
		name: name, attr: stringAttr(desc, true), decode: decodeString(key),
		encode: func(v attr.Value, _ values) map[string]any {
			return map[string]any{key: v.(types.String).ValueString()}
		},
		check: func(v attr.Value) string { return check(v.(types.String).ValueString()) },
	}
}

// option is one value of an enum: its name in Terraform and on the wire.
type option struct {
	name string
	wire any
}

// enumField is a string attribute whose values map to DSM's.
func enumField(name, key, desc string, options ...option) field {
	names := make([]string, 0, len(options))
	for _, o := range options {
		names = append(names, "`"+o.name+"`")
	}

	return field{
		name: name, attr: stringAttr(desc+" One of "+strings.Join(names, ", ")+".", true),
		decode: lenient(func(o dsm.Object) attr.Value { return decodeEnum(o, key, options) }),
		encode: func(v attr.Value, _ values) map[string]any {
			return map[string]any{key: enumWire(v.(types.String).ValueString(), options)}
		},
		check: func(v attr.Value) string {
			s := v.(types.String).ValueString()
			for _, o := range options {
				if o.name == s {
					return ""
				}
			}

			return fmt.Sprintf("%q is not one of %s.", s, strings.Join(names, ", "))
		},
	}
}

func enumWire(name string, options []option) any {
	for _, o := range options {
		if o.name == name {
			return o.wire
		}
	}

	return nil
}

// decodeEnum names DSM's value; a value the provider does not know reads as
// its JSON text, so state still shows it.
func decodeEnum(o dsm.Object, key string, options []option) attr.Value {
	raw, ok := o[key]
	if !ok {
		return types.StringNull()
	}

	var have any
	if json.Unmarshal(raw, &have) != nil || have == nil {
		return types.StringNull()
	}

	for _, opt := range options {
		if fmt.Sprint(have) == fmt.Sprint(opt.wire) {
			return types.StringValue(opt.name)
		}
	}

	return types.StringValue(strings.TrimSpace(string(raw)))
}

func rangeCheck(lo, hi int64) func(int64) string {
	return func(n int64) string {
		if n < lo || n > hi {
			return fmt.Sprintf("Must be between %d and %d; got %d.", lo, hi, n)
		}

		return ""
	}
}

// portCheck admits a TCP or UDP port.
func portCheck(n int64) string {
	if n < 1 || n > 65535 {
		return fmt.Sprintf("A port is between 1 and 65535; got %d.", n)
	}

	return ""
}

func ipv4Check(s string) string {
	a, err := netip.ParseAddr(s)
	if err != nil || !a.Is4() {
		return fmt.Sprintf("%q is not an IPv4 address.", s)
	}

	return ""
}

// shareNameCheck admits a shared folder's name: one path segment.
func shareNameCheck(s string) string {
	if s == "" || strings.ContainsAny(s, "/\\") || s == "." || s == ".." {
		return fmt.Sprintf("%q is not a shared folder's name.", s)
	}

	return ""
}

// stringSet returns a set's strings, sorted.
func stringSet(v attr.Value) []string {
	set, ok := v.(types.Set)
	if !ok || !kit.Known(set) {
		return nil
	}

	var out []string

	for _, e := range set.Elements() {
		if s, ok := e.(types.String); ok && kit.Known(s) {
			out = append(out, s.ValueString())
		}
	}

	slices.Sort(out)

	return out
}

// decodeStrings reads a JSON array of strings into a set; null when DSM does
// not return the key.
func decodeStrings(o dsm.Object, key string) attr.Value {
	var list []string
	if raw, ok := o[key]; !ok || json.Unmarshal(raw, &list) != nil || list == nil {
		return types.SetNull(types.StringType)
	}

	return setOfStrings(list)
}

func setOfStrings(list []string) attr.Value {
	elems := make([]attr.Value, 0, len(list))
	for _, s := range list {
		elems = append(elems, types.StringValue(s))
	}

	return types.SetValueMust(types.StringType, elems)
}

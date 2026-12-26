// Package security holds the Security panel's resources and data sources:
// the firewall's state, profiles and lookups (read only), the system
// services, Auto Block and its lists, Account Protection, DoS protection and
// Security Advisor.
package security

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a write waits for DSM to show it.
const readBackBudget = 30 * time.Second

func boolSetting(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}}
}

func intSetting(desc string) schema.Int64Attribute {
	return schema.Int64Attribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{kit.KeepUnset()}}
}

func stringSetting(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}}
}

// checkMapValues adds an attribute error for each null value of the map
// attribute name; the error says what its values are.
func checkMapValues(d *diag.Diagnostics, name string, m types.Map, what string) {
	values := m.Elements()

	for _, k := range slices.Sorted(maps.Keys(values)) {
		if values[k].IsNull() {
			d.AddAttributeError(path.Root(name).AtMapKey(k), "Missing value in "+name,
				quote(k)+" is null. Give it "+what+", or leave the key out.")
		}
	}
}

// mapValues returns the values of m, or nil when m is null or unknown. Every
// value must be known, as at apply time.
func mapValues[T any](ctx context.Context, m types.Map, diags *diag.Diagnostics) map[string]T {
	if !kit.Known(m) {
		return nil
	}

	out := map[string]T{}
	diags.Append(m.ElementsAs(ctx, &out, false)...)

	return out
}

// managedMap is what DSM has as a map attribute: the keys of managed, or
// every key when managed is nil, as when the configuration leaves the map
// unset and after an import. A key DSM no longer has drops out.
func managedMap[T any](ctx context.Context, elem attr.Type, have, managed map[string]T, diags *diag.Diagnostics) types.Map {
	shown := map[string]T{}

	for k, v := range have {
		if _, ok := managed[k]; ok || managed == nil {
			shown[k] = v
		}
	}

	m, d := types.MapValueFrom(ctx, elem, shown)
	diags.Append(d...)

	return m
}

// mapShows reports whether have holds every key of want with its value.
func mapShows[T comparable](have, want map[string]T) bool {
	for k, w := range want {
		if h, ok := have[k]; !ok || h != w {
			return false
		}
	}

	return true
}

// namesModel is a data source that lists names.
type namesModel struct {
	Names []types.String `tfsdk:"names"`
}

func stringValues(in []string) []types.String {
	out := make([]types.String, 0, len(in))
	for _, s := range in {
		out = append(out, types.StringValue(s))
	}

	return out
}

func computedText(desc string) dsschema.StringAttribute {
	return dsschema.StringAttribute{Description: desc, Computed: true}
}

func quote(s string) string { return strconv.Quote(s) }

func quoteAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, quote(s))
	}

	if len(out) == 0 {
		return []string{"none"}
	}

	return out
}

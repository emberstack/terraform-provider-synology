// Package security holds the Security panel's resources and data sources:
// the firewall's state, profiles and lookups (read only), the system
// services, Auto Block and its lists, Account Protection, DoS protection and
// Security Advisor.
package security

import (
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a write waits for DSM to show it.
const readBackBudget = 30 * time.Second

// value is a configuration value: set or not, known or not.
type value interface {
	IsNull() bool
	IsUnknown() bool
}

func known(v value) bool { return !v.IsNull() && !v.IsUnknown() }

func boolPtr(v types.Bool) *bool {
	if !known(v) {
		return nil
	}

	b := v.ValueBool()

	return &b
}

func int64Ptr(v types.Int64) *int64 {
	if !known(v) {
		return nil
	}

	n := v.ValueInt64()

	return &n
}

func stringPtr(v types.String) *string {
	if !known(v) {
		return nil
	}

	s := v.ValueString()

	return &s
}

// differs reports whether a configured value (nil: not configured) differs
// from what DSM has.
func differs[T comparable](want, have *T) bool { return want != nil && (have == nil || *have != *want) }

func boolSetting(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}}
}

func intSetting(desc string) schema.Int64Attribute {
	return schema.Int64Attribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{kit.KeepUnset()}}
}

func stringSetting(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}

	return *p
}

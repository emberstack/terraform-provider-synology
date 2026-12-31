package provider

import (
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// WithFamily adds a family to the provider, for tests that exercise shared
// machinery through resources and actions of their own.
func WithFamily(f kit.Family) Option {
	return func(p *synologyProvider) { p.families = append(p.families[:len(p.families):len(p.families)], f) }
}

// Families returns the families the provider serves.
func Families() []kit.Family { return families }

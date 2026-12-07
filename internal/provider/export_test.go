package provider

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// WithFamily adds a family to the provider, for tests that exercise shared
// machinery through resources and actions of their own.
func WithFamily(f kit.Family) Option {
	return func(p *synologyProvider) { p.families = append(p.families[:len(p.families):len(p.families)], f) }
}

// WithoutNASBinding turns the NAS lookup off, so resources are neither bound
// nor checked, as before the binding existed.
func WithoutNASBinding() Option {
	return func(p *synologyProvider) { p.identify = func(*client.Client) kit.NASIdentity { return nil } }
}

// Families returns the families the provider serves.
func Families() []kit.Family { return families }

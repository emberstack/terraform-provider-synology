package kit

import (
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// ProviderData is what the provider hands to every resource, data source and
// action in Configure.
type ProviderData struct {
	Client *client.Client

	// ReadBackBudget, when set, replaces every resource's own read-back
	// budget. Tests shorten it so a write DSM never shows fails fast.
	ReadBackBudget time.Duration
}

// Budget returns the read-back budget for a resource whose own is d.
func (p *ProviderData) Budget(d time.Duration) time.Duration {
	if p.ReadBackBudget > 0 {
		return p.ReadBackBudget
	}

	return d
}

// ProviderDataFrom converts the framework's ProviderData. It returns nil
// without error when the provider is not configured yet, which happens during
// validation.
func ProviderDataFrom(providerData any) (*ProviderData, diag.Diagnostics) {
	var diags diag.Diagnostics

	if providerData == nil {
		return nil, diags
	}

	data, ok := providerData.(*ProviderData)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("expected *kit.ProviderData, got %T; this is a provider bug", providerData))
		return nil, diags
	}

	return data, diags
}

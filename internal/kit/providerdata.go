package kit

import (
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// ProviderData is what the provider hands to every resource and data source
// in Configure.
type ProviderData struct {
	Client *client.Client

	// ReadBackBudget, when set, replaces every resource's own read-back
	// budget. Tests shorten it so a write DSM never shows fails fast.
	ReadBackBudget time.Duration

	// AllowScriptTasks is the provider's opt-in to manage and run tasks that
	// execute scripts on DSM (allow_script_tasks).
	AllowScriptTasks bool
	// AllowRootTasks is the further opt-in for such tasks owned by root
	// (allow_root_tasks).
	AllowRootTasks bool

	// Identify reads which NAS the client reaches, for the NAS binding
	// (BindToNAS). Nil turns the binding off.
	Identify NASIdentity
	// AllowNASRebind is the provider's opt-in to bind resources that are
	// bound to another NAS to the one the client reaches, instead of refusing
	// them (allow_nas_rebind).
	AllowNASRebind bool

	nasCache nasCache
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

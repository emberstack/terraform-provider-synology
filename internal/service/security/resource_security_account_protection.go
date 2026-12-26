package security

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

const accountProtectionGroup = "account_protection"

// NewSecurityAccountProtectionResource returns the
// synology_security_account_protection resource.
func NewSecurityAccountProtectionResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "security_account_protection",
		Group:    accountProtectionGroup,
		Kind:     "Account Protection settings",
		Description: "DSM's Account Protection (Control Panel > Security > Account): locks an account out of a client after too " +
			"many failed sign-ins, with separate limits for untrusted clients and for trusted ones (clients that signed in " +
			"before). While it is on, failed sign-ins of the account Terraform uses can lock Terraform out.",
		Lock: accountProtectionGroup,
		Settings: []settingsgroup.Setting{
			{Name: "enabled", Kind: settingsgroup.Bool, Description: "Whether Account Protection is on."},
			{Name: "untrusted_attempts", Kind: settingsgroup.Int, Description: "Failed sign-ins from an untrusted client that lock the account out of it, 1 to 999."},
			{Name: "untrusted_within_minutes", Kind: settingsgroup.Int, Description: "The window, in minutes, for `untrusted_attempts`, 1 to 999."},
			{Name: "untrusted_lock_minutes", Kind: settingsgroup.Int, Description: "How long an untrusted client stays locked out, in minutes, 0 to 999."},
			{Name: "trusted_attempts", Kind: settingsgroup.Int, Description: "Failed sign-ins from a trusted client that lock the account out of it, 1 to 999."},
			{Name: "trusted_within_minutes", Kind: settingsgroup.Int, Description: "The window, in minutes, for `trusted_attempts`, 1 to 999."},
			{Name: "trusted_lock_minutes", Kind: settingsgroup.Int, Description: "How long a trusted client stays locked out, in minutes, 0 to 999."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			s, err := dsmsecurity.GetAccountProtection(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.BoolValue(v, "enabled", s.Enabled)
			settingsgroup.IntValue(v, "untrusted_attempts", s.UntrustedAttempts)
			settingsgroup.IntValue(v, "untrusted_within_minutes", s.UntrustedWithinMinutes)
			settingsgroup.IntValue(v, "untrusted_lock_minutes", s.UntrustedLockMinutes)
			settingsgroup.IntValue(v, "trusted_attempts", s.TrustedAttempts)
			settingsgroup.IntValue(v, "trusted_within_minutes", s.TrustedWithinMinutes)
			settingsgroup.IntValue(v, "trusted_lock_minutes", s.TrustedLockMinutes)

			return v, nil
		},
		// DSM keeps a setting a write leaves out.
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			return dsmsecurity.SetAccountProtection(ctx, c, dsmsecurity.AccountProtection{
				Enabled:                settingsgroup.BoolOf(changed, "enabled"),
				UntrustedAttempts:      settingsgroup.IntOf(changed, "untrusted_attempts"),
				UntrustedWithinMinutes: settingsgroup.IntOf(changed, "untrusted_within_minutes"),
				UntrustedLockMinutes:   settingsgroup.IntOf(changed, "untrusted_lock_minutes"),
				TrustedAttempts:        settingsgroup.IntOf(changed, "trusted_attempts"),
				TrustedWithinMinutes:   settingsgroup.IntOf(changed, "trusted_within_minutes"),
				TrustedLockMinutes:     settingsgroup.IntOf(changed, "trusted_lock_minutes"),
			})
		},
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			for _, trust := range []string{"untrusted", "trusted"} {
				for _, limit := range []struct {
					name    string
					minimum int64
				}{{"attempts", 1}, {"within_minutes", 1}, {"lock_minutes", 0}} {
					name := trust + "_" + limit.name
					kit.CheckBetween(diags, path.Root(name), settingsgroup.IntOf(want, name), limit.minimum, 999)
				}
			}
		},
	})
}

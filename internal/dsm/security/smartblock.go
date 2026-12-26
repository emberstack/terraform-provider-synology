package security

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// AccountProtection is Account Protection's settings (SYNO.Core.SmartBlock):
// how many failed sign-ins within how many minutes lock a client out, and for
// how long, for untrusted and for trusted clients. A field DSM did not return
// is nil.
type AccountProtection struct {
	Enabled                *bool
	UntrustedAttempts      *int64
	UntrustedWithinMinutes *int64
	UntrustedLockMinutes   *int64
	TrustedAttempts        *int64
	TrustedWithinMinutes   *int64
	TrustedLockMinutes     *int64
}

// GetAccountProtection reads Account Protection's settings.
func GetAccountProtection(ctx context.Context, c *client.Client) (AccountProtection, error) {
	var o dsm.Object

	if err := c.Call(ctx, MethodSmartBlockGet, client.Params{}, &o); err != nil {
		return AccountProtection{}, err
	}

	return AccountProtection{
		Enabled:                o.Bool("enabled"),
		UntrustedAttempts:      o.Int("untrust_try"),
		UntrustedWithinMinutes: o.Int("untrust_minute"),
		UntrustedLockMinutes:   o.Int("untrust_lock"),
		TrustedAttempts:        o.Int("trust_try"),
		TrustedWithinMinutes:   o.Int("trust_minute"),
		TrustedLockMinutes:     o.Int("trust_lock"),
	}, nil
}

// SetAccountProtection writes the settings that are not nil.
func SetAccountProtection(ctx context.Context, c *client.Client, w AccountProtection) error {
	p := client.Params{}

	if w.Enabled != nil {
		p["enabled"] = *w.Enabled
	}

	for key, v := range map[string]*int64{
		"untrust_try": w.UntrustedAttempts, "untrust_minute": w.UntrustedWithinMinutes, "untrust_lock": w.UntrustedLockMinutes,
		"trust_try": w.TrustedAttempts, "trust_minute": w.TrustedWithinMinutes, "trust_lock": w.TrustedLockMinutes,
	} {
		if v != nil {
			p[key] = *v
		}
	}

	return c.Call(ctx, MethodSmartBlockSet, p, nil)
}

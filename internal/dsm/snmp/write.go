package snmp

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Write is one set. The three switches are always sent; a nil field and a
// zero secret are left out, so DSM keeps them.
type Write struct {
	Enabled      bool
	V1V2CEnabled bool
	V3Enabled    bool

	Community client.Secret

	V3User            *string
	V3AuthProtocol    *string
	V3AuthPassword    client.Secret
	V3Privacy         *bool
	V3PrivacyType     *string
	V3PrivacyPassword client.Secret

	SystemName *string
	Location   *string
	Contact    *string
}

// Set writes w.
func Set(ctx context.Context, c *client.Client, w Write) error {
	p := client.Params{
		"enable_snmp":      w.Enabled,
		"enable_snmp_v1v2": w.V1V2CEnabled,
		"enable_snmp_v3":   w.V3Enabled,
	}

	secret := func(key string, s client.Secret) {
		if !s.IsZero() {
			p[key] = s
		}
	}

	str := func(key string, v *string) {
		if v != nil {
			p[key] = *v
		}
	}

	secret("rocommunity", w.Community)
	str("rouser", w.V3User)
	str("auth_type", w.V3AuthProtocol)
	secret("password", w.V3AuthPassword)

	if w.V3Privacy != nil {
		p["enable_privacy"] = *w.V3Privacy
	}

	str("privacy_type", w.V3PrivacyType)
	secret("privacy_key", w.V3PrivacyPassword)
	str("name", w.SystemName)
	str("location", w.Location)
	str("contact", w.Contact)

	return c.Call(ctx, MethodSet, p, nil)
}

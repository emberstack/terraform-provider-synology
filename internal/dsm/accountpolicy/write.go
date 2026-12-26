package accountpolicy

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// SetPasswordStrength writes the strength rules: {} when s is not enabled,
// otherwise all nine keys. The other password-policy keys stay as they are.
func SetPasswordStrength(ctx context.Context, c *client.Client, s Strength) error {
	sp := map[string]any{}
	if s.Enabled {
		sp = map[string]any{
			"exclude_username":        s.ExcludeUsername,
			"mixed_case":              s.MixedCase,
			"included_numeric_char":   s.Digit,
			"included_special_char":   s.SpecialCharacter,
			"exclude_common_password": s.ExcludeCommon,
			"min_length_enable":       s.MinLengthEnabled,
			"min_length":              s.MinLength,
			"exclude_history":         s.HistoryEnabled,
			"history_num":             s.HistoryCount,
		}
	}

	return c.Call(ctx, MethodPasswordSet, client.Params{"strong_password": sp}, nil)
}

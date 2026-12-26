package accountpolicy

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Strength is DSM's password strength rules (strong_password). A key DSM
// leaves out reads as false or 0.
type Strength struct {
	// Enabled is false while strong_password is empty.
	Enabled          bool
	ExcludeUsername  bool
	MixedCase        bool
	Digit            bool
	SpecialCharacter bool
	ExcludeCommon    bool
	MinLengthEnabled bool
	MinLength        int64
	HistoryEnabled   bool
	HistoryCount     int64
}

// PasswordStrength reads the strength rules.
func PasswordStrength(ctx context.Context, c *client.Client) (Strength, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodPasswordGet, client.Params{}, &data); err != nil {
		return Strength{}, err
	}

	raw, ok := data["strong_password"]
	if !ok {
		return Strength{}, &client.UnexpectedReplyError{API: MethodPasswordGet.API, Method: MethodPasswordGet.Name, What: "the reply has no strong_password"}
	}

	var sp dsm.Object
	if err := json.Unmarshal(raw, &sp); err != nil || sp == nil {
		return Strength{}, &client.UnexpectedReplyError{API: MethodPasswordGet.API, Method: MethodPasswordGet.Name, What: "strong_password is not an object"}
	}

	if len(sp) == 0 {
		return Strength{}, nil
	}

	flag := func(key string) bool { v := sp.Bool(key); return v != nil && *v }
	number := func(key string) int64 {
		if v := sp.Int(key); v != nil {
			return *v
		}

		return 0
	}

	return Strength{
		Enabled:          true,
		ExcludeUsername:  flag("exclude_username"),
		MixedCase:        flag("mixed_case"),
		Digit:            flag("included_numeric_char"),
		SpecialCharacter: flag("included_special_char"),
		ExcludeCommon:    flag("exclude_common_password"),
		MinLengthEnabled: flag("min_length_enable"),
		MinLength:        number("min_length"),
		HistoryEnabled:   flag("exclude_history"),
		HistoryCount:     number("history_num"),
	}, nil
}

// CommonUsernames returns the user names DSM's UI refuses for a new or
// renamed user.
func CommonUsernames(ctx context.Context, c *client.Client) ([]string, error) {
	var data json.RawMessage
	if err := c.Call(ctx, MethodUsernameList, client.Params{}, &data); err != nil {
		return nil, err
	}

	var names []string
	if err := json.Unmarshal(data, &names); err != nil || names == nil {
		return nil, &client.UnexpectedReplyError{API: MethodUsernameList.API, Method: MethodUsernameList.Name, What: "the reply is not an array of names"}
	}

	return names, nil
}

package accountpolicy_test

import (
	"context"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/accountpolicy"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.User.PasswordPolicy and .UsernamePolicy answer
// the calls the provider makes. It changes the strength rules and puts them
// back.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	names, err := accountpolicy.CommonUsernames(ctx, c)
	if err != nil || !slices.Contains(names, "admin") {
		t.Errorf("common user names = %v, %v", names, err)
	}

	before, err := accountpolicy.PasswordStrength(ctx, c)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	defer func() {
		if err := accountpolicy.SetPasswordStrength(ctx, c, before); err != nil {
			t.Errorf("restore: %v", err)
		}
	}()

	changed := before
	changed.Enabled, changed.MinLengthEnabled, changed.MinLength, changed.ExcludeCommon = true, true, 10, !before.ExcludeCommon

	if err := accountpolicy.SetPasswordStrength(ctx, c, changed); err != nil {
		t.Errorf("set: %v", err)
	}

	if got, err := accountpolicy.PasswordStrength(ctx, c); err != nil || got != changed {
		t.Errorf("after set, strength = %+v, %v; want %+v", got, err, changed)
	}

	// An incomplete strong_password object is refused, and changes nothing.
	err = c.Call(ctx, accountpolicy.MethodPasswordSet, client.Params{"strong_password": map[string]any{"mixed_case": true}}, nil)
	if client.ErrorCode(err) != accountpolicy.CodeIncomplete {
		t.Errorf("an incomplete set answered %v, want code %d", err, accountpolicy.CodeIncomplete)
	}

	if got, err := accountpolicy.PasswordStrength(ctx, c); err != nil || got != changed {
		t.Errorf("after a refused set, strength = %+v, %v; want %+v", got, err, changed)
	}
}

func TestAccountPolicyContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.User.PasswordPolicy.", "SYNO.Core.User.UsernamePolicy.")
}

// TestAccAccountPolicyContract changes the password strength rules, a
// setting DSM keeps once, so it runs only with settings writes allowed, and
// restores them.
func TestAccAccountPolicyContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (accountpolicy.Strength, error) {
			return accountpolicy.PasswordStrength(ctx, c)
		},
		func(ctx context.Context, s accountpolicy.Strength) error {
			return accountpolicy.SetPasswordStrength(ctx, c, s)
		})

	contract(t, c)
}

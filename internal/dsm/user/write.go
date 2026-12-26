package user

import (
	"context"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// AccountsLock is the in-process lock every write to local users, groups and
// group members holds: DSM answers 3112 (another change is being applied)
// to a user create that overlaps another.
const AccountsLock = "local accounts"

// Account is what a create or set writes to a user besides its name.
type Account struct {
	// Password is left out of a set while it is zero, so DSM keeps the
	// current one.
	Password    client.Secret
	Description string
	Email       string
	Settings    AccountSettings
}

// AccountSettings are the fields create and set carry only when the caller
// manages them; a nil field is left out, so DSM keeps (or, on create,
// defaults) it.
type AccountSettings struct {
	// Expired is "normal", "now" (disabled) or a date "Y/n/j".
	Expired              *string
	CannotChangePassword *bool
	PasswordNeverExpires *bool
}

func (s AccountSettings) add(p client.Params) {
	if s.Expired != nil {
		p["expired"] = *s.Expired
	}

	if s.CannotChangePassword != nil {
		p["cannot_chg_passwd"] = *s.CannotChangePassword
	}

	if s.PasswordNeverExpires != nil {
		p["passwd_never_expire"] = *s.PasswordNeverExpires
	}
}

// Create creates a local user. It never asks DSM to mail the password.
func Create(ctx context.Context, c *client.Client, name string, a Account) error {
	p := client.Params{
		"name":        name,
		"password":    a.Password,
		"description": a.Description,
		"email":       a.Email,
	}
	a.Settings.add(p)

	defer dsm.Serialize(c, AccountsLock)()

	return c.Call(ctx, MethodCreate, p, nil)
}

// Set writes a user's description and email, and the password and account
// settings a carries. Once DSM acknowledged a new password for the account the
// provider signs in with, c uses it.
func Set(ctx context.Context, c *client.Client, name string, a Account) error {
	p := client.Params{
		"name":        name,
		"description": a.Description,
		"email":       a.Email,
	}

	if !a.Password.IsZero() {
		p["password"] = a.Password
	}

	a.Settings.add(p)

	defer dsm.Serialize(c, AccountsLock)()

	if err := c.Call(ctx, MethodSet, p, nil); err != nil {
		return err
	}

	if !a.Password.IsZero() && strings.EqualFold(name, c.Username()) {
		c.AdoptPassword(a.Password)
	}

	return nil
}

// Delete deletes a local user.
func Delete(ctx context.Context, c *client.Client, name string) error {
	defer dsm.Serialize(c, AccountsLock)()

	return c.Call(ctx, MethodDelete, client.Params{"name": name}, nil)
}

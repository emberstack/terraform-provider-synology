package user

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// AccountsLock is the in-process lock every write to local users, groups and
// group members holds: DSM answers 3112 (another change is being applied)
// to a user create that overlaps another.
const AccountsLock = "local accounts"

// Flags are the account settings create and set carry only when the caller
// manages them; a nil field is left out, so DSM keeps (or, on create,
// defaults) it.
type Flags struct {
	// Expired is "normal", "now" (disabled) or a date "Y/n/j".
	Expired              *string
	CannotChangePassword *bool
	PasswordNeverExpires *bool
}

func (f Flags) add(p client.Params) {
	if f.Expired != nil {
		p["expired"] = *f.Expired
	}

	if f.CannotChangePassword != nil {
		p["cannot_chg_passwd"] = *f.CannotChangePassword
	}

	if f.PasswordNeverExpires != nil {
		p["passwd_never_expire"] = *f.PasswordNeverExpires
	}
}

// Create creates a local user. It never asks DSM to mail the password.
func Create(ctx context.Context, c *client.Client, name string, password client.Secret, description, email string) error {
	return CreateWith(ctx, c, name, password, description, email, Flags{})
}

// CreateWith creates a local user with the account settings in flags.
func CreateWith(ctx context.Context, c *client.Client, name string, password client.Secret, description, email string, flags Flags) error {
	p := client.Params{
		"name":        name,
		"password":    password,
		"description": description,
		"email":       email,
	}
	flags.add(p)

	defer dsm.Serialize(c, AccountsLock)()

	return c.Call(ctx, MethodCreate, p, nil)
}

// Set writes a user's description and email, and its password when password
// is not zero. Without a password the request carries no password key, so the
// current password stays.
func Set(ctx context.Context, c *client.Client, name string, password client.Secret, description, email string) error {
	return SetWith(ctx, c, name, password, description, email, Flags{})
}

// SetWith is Set with the account settings in flags.
func SetWith(ctx context.Context, c *client.Client, name string, password client.Secret, description, email string, flags Flags) error {
	p := client.Params{
		"name":        name,
		"description": description,
		"email":       email,
	}

	if !password.IsZero() {
		p["password"] = password
	}

	flags.add(p)

	defer dsm.Serialize(c, AccountsLock)()

	return c.Call(ctx, MethodSet, p, nil)
}

// Delete deletes a local user.
func Delete(ctx context.Context, c *client.Client, name string) error {
	defer dsm.Serialize(c, AccountsLock)()

	return c.Call(ctx, MethodDelete, client.Params{"name": name}, nil)
}

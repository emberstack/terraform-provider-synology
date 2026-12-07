package group

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// accountsLock is user.AccountsLock: every write to local users, groups and
// group members holds it.
const accountsLock = "local accounts"

// Create creates a local group.
func Create(ctx context.Context, c *client.Client, name, description string) error {
	defer dsm.Serialize(c, accountsLock)()

	return c.Call(ctx, MethodCreate, client.Params{"name": name, "description": description}, nil)
}

// Set writes a group's description.
func Set(ctx context.Context, c *client.Client, name, description string) error {
	defer dsm.Serialize(c, accountsLock)()

	return c.Call(ctx, MethodSet, client.Params{"name": name, "description": description}, nil)
}

// Delete deletes a local group.
func Delete(ctx context.Context, c *client.Client, name string) error {
	defer dsm.Serialize(c, accountsLock)()

	return c.Call(ctx, MethodDelete, client.Params{"name": []string{name}}, nil)
}

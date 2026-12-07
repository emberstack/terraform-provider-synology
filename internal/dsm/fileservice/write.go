package fileservice

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// CreateRsyncAccount gives the DSM user name an rsync account with password.
func CreateRsyncAccount(ctx context.Context, c *client.Client, name string, password client.Secret) error {
	return c.Call(ctx, MethodRsyncAccountCreate, client.Params{"name": name, "password": password}, nil)
}

// SetRsyncAccountPassword changes the password of name's rsync account.
func SetRsyncAccountPassword(ctx context.Context, c *client.Client, name string, password client.Secret) error {
	return c.Call(ctx, MethodRsyncAccountSet, client.Params{"name": name, "password": password}, nil)
}

// DeleteRsyncAccount removes name's rsync account. The DSM user stays.
func DeleteRsyncAccount(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodRsyncAccountDelete, client.Params{"name_list": []string{name}}, nil)
}

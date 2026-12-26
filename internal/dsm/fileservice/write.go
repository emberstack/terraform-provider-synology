package fileservice

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Set writes params, and nothing else, to a setting group, with the group's
// fixed parameters. Write adds the keys DSM wants with every set.
func Set(ctx context.Context, c *client.Client, g Group, params map[string]any) error {
	p := client.Params{}
	maps.Copy(p, g.Fixed)
	maps.Copy(p, params)

	return c.Call(ctx, g.Set, p, nil)
}

// Write changes the settings changed holds. The group's required keys it does
// not hold carry the values of current, DSM's reply to the group's Get, read
// under the lock the caller holds.
func Write(ctx context.Context, c *client.Client, g Group, current dsm.Object, changed map[string]any) error {
	p := maps.Clone(changed)
	if p == nil {
		p = map[string]any{}
	}

	for _, key := range g.Required {
		if _, ok := p[key]; ok {
			continue
		}

		if raw, ok := current[key]; ok {
			p[key] = raw
		}
	}

	for _, key := range g.Flags {
		if v, ok := p[key]; ok {
			p[key] = boolean(v)
		}
	}

	return Set(ctx, c, g, p)
}

// boolean returns v, a flag as DSM answers it (0 or 1), as a boolean; a value
// that is no flag stays as it is.
func boolean(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}

	if b := (dsm.Object{"flag": raw}).Bool("flag"); b != nil {
		return *b
	}

	return v
}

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

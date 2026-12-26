package security

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// DoS returns whether DoS protection is on for each of adapters. DSM answers
// CodeBadParameter when one is not an interface it has.
func DoS(ctx context.Context, c *client.Client, adapters []string) (map[string]bool, error) {
	configs := make([]map[string]string, 0, len(adapters))
	for _, a := range adapters {
		configs = append(configs, map[string]string{"adapter": a})
	}

	var data json.RawMessage

	if err := c.Call(ctx, MethodDoSGet, client.Params{"configs": configs}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodDoSGet, data)
	if err != nil {
		return nil, err
	}

	out := make(map[string]bool, len(items))

	for _, o := range items {
		name, on := o.String("adapter"), o.Bool("dos_protect_enable")
		if name == nil || on == nil {
			return nil, &client.UnexpectedReplyError{API: MethodDoSGet.API, Method: MethodDoSGet.Name, What: "an adapter lacks its name or dos_protect_enable"}
		}

		out[*name] = *on
	}

	for _, a := range adapters {
		if _, ok := out[a]; !ok {
			return nil, &client.UnexpectedReplyError{API: MethodDoSGet.API, Method: MethodDoSGet.Name, What: "the reply leaves out an adapter asked for"}
		}
	}

	return out, nil
}

// DoSAdapters returns the firewall adapters DoS protection takes, the network
// interfaces DSM has, each with whether it is on. DSM answers
// CodeBadParameter to a get for any other adapter (global, vpn, an interface
// the model lacks), so each is asked on its own.
func DoSAdapters(ctx context.Context, c *client.Client) (map[string]bool, error) {
	names, err := AdapterNames(ctx, c)
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for _, name := range names {
		on, err := DoS(ctx, c, []string{name})

		switch {
		case client.ErrorCode(err) == CodeBadParameter:
			continue
		case err != nil:
			return nil, err
		}

		out[name] = on[name]
	}

	return out, nil
}

// SetDoS writes DoS protection for the adapters in want. The Control Panel
// always sends every adapter DSM has.
func SetDoS(ctx context.Context, c *client.Client, want map[string]bool) error {
	configs := make([]map[string]any, 0, len(want))
	for _, a := range slices.Sorted(maps.Keys(want)) {
		configs = append(configs, map[string]any{"adapter": a, "dos_protect_enable": want[a]})
	}

	return c.Call(ctx, MethodDoSSet, client.Params{"configs": configs}, nil)
}

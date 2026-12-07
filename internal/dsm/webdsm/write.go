package webdsm

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// SetExternal writes all three keys, as Control Panel does: nil ports as
// null, which clears them.
func SetExternal(ctx context.Context, c *client.Client, e External) error {
	defer dsm.Serialize(c, externalAPI)()

	p := client.Params{"hostname": e.Hostname, "http_port": nil, "https_port": nil}
	if e.HTTPPort != nil {
		p["http_port"] = *e.HTTPPort
	}

	if e.HTTPSPort != nil {
		p["https_port"] = *e.HTTPSPort
	}

	return c.Call(ctx, MethodExternalSet, p, nil)
}

package webdsm

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Web is where DSM serves its own web interface and Web API.
type Web struct {
	HTTPPort  int64
	HTTPSPort int64
	// FQDN is DSM's custom domain, or nil.
	FQDN *string
}

// GetWeb reads DSM's own ports and domain.
func GetWeb(ctx context.Context, c *client.Client) (Web, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodWebGet, client.Params{}, &data); err != nil {
		return Web{}, err
	}

	http, https := data.Int("http_port"), data.Int("https_port")
	if http == nil || https == nil {
		return Web{}, &client.UnexpectedReplyError{API: MethodWebGet.API, Method: MethodWebGet.Name, What: "the reply lacks http_port or https_port"}
	}

	w := Web{HTTPPort: *http, HTTPSPort: *https}
	if fqdn := data.String("fqdn"); fqdn != nil && *fqdn != "" {
		w.FQDN = fqdn
	}

	return w, nil
}

// External is the address DSM puts in the links it generates, such as in
// sharing links and notifications. Empty Hostname and nil ports are unset.
type External struct {
	Hostname  string
	HTTPPort  *int64
	HTTPSPort *int64
}

// GetExternal reads the external access address.
func GetExternal(ctx context.Context, c *client.Client) (External, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodExternalGet, client.Params{}, &data); err != nil {
		return External{}, err
	}

	host := data.String("hostname")
	if host == nil {
		return External{}, &client.UnexpectedReplyError{API: MethodExternalGet.API, Method: MethodExternalGet.Name, What: "the reply has no hostname"}
	}

	return External{Hostname: *host, HTTPPort: data.Int("http_port"), HTTPSPort: data.Int("https_port")}, nil
}

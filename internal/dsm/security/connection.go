package security

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// webProtocol is the protocol of a DSM web session in the connection list.
const webProtocol = "HTTP/HTTPS"

// SessionAddresses returns the addresses DSM shows the web sessions of user
// coming from, in its list of current connections (Resource Monitor >
// Connections), which has one entry per account and address. The provider's
// own session is among them, but DSM marks none as the caller's for a client
// without a device id, so every address of the account counts. An entry whose
// from is not an IP address is left out.
func SessionAddresses(ctx context.Context, c *client.Client, user string) ([]netip.Addr, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodConnectionsGet, client.Params{"offset": 0, "limit": -1}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodConnectionsGet, data, "items")
	if err != nil {
		return nil, err
	}

	var out []netip.Addr

	for _, o := range items {
		who, from, protocol := o.String("who"), o.String("from"), o.String("protocol")
		if who == nil || from == nil || protocol == nil || !strings.EqualFold(*who, user) || *protocol != webProtocol {
			continue
		}

		if a, err := netip.ParseAddr(*from); err == nil {
			out = append(out, a.Unmap())
		}
	}

	return out, nil
}

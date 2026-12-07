package ddns

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// unsetIPv6 is how ExtIP reports that DSM has no external IPv6 address.
const unsetIPv6 = "0:0:0:0:0:0:0:0"

// ExternalAddress is one external address DSM reports: for the WAN, or for a
// high-availability node ("ha0", ...). Nil means DSM reports none.
type ExternalAddress struct {
	Type string
	IPv4 *string
	IPv6 *string
}

// Interface is one network interface and its addresses.
type Interface struct {
	Name string
	IPv4 *string
	IPv6 []string
}

func nonEmpty(p *string) *string {
	if p == nil || *p == "" || *p == unsetIPv6 {
		return nil
	}

	return p
}

// ExternalAddresses returns the external addresses DSM reports, sorted by
// type.
func ExternalAddresses(ctx context.Context, c *client.Client) ([]ExternalAddress, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodExternalIP, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodExternalIP, data)
	if err != nil {
		return nil, err
	}

	out := make([]ExternalAddress, 0, len(items))

	for _, o := range items {
		kind := o.String("type")
		if kind == nil {
			return nil, &client.UnexpectedReplyError{API: MethodExternalIP.API, Method: MethodExternalIP.Name, What: "an address lacks its type"}
		}

		out = append(out, ExternalAddress{Type: *kind, IPv4: nonEmpty(o.String("ip")), IPv6: nonEmpty(o.String("ipv6"))})
	}

	slices.SortStableFunc(out, func(a, b ExternalAddress) int { return strings.Compare(a.Type, b.Type) })

	return out, nil
}

// Interfaces returns DSM's network interfaces, sorted by name.
func Interfaces(ctx context.Context, c *client.Client) ([]Interface, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodInterfaces, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodInterfaces, data)
	if err != nil {
		return nil, err
	}

	out := make([]Interface, 0, len(items))

	for _, o := range items {
		name := o.String("ifname")
		if name == nil {
			return nil, &client.UnexpectedReplyError{API: MethodInterfaces.API, Method: MethodInterfaces.Name, What: "an interface lacks its name"}
		}

		iface := Interface{Name: *name, IPv4: nonEmpty(o.String("ip")), IPv6: []string{}}

		if raw, ok := o["ipv6"]; ok {
			var v6 []string
			if json.Unmarshal(raw, &v6) == nil {
				for _, a := range v6 {
					if a != "" {
						iface.IPv6 = append(iface.IPv6, a)
					}
				}
			}
		}

		out = append(out, iface)
	}

	slices.SortFunc(out, func(a, b Interface) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

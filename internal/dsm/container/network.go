package container

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Network is one Docker network as Container Manager lists it. Compose-made
// networks are listed too; nothing marks them.
type Network struct {
	ID     string
	Name   string
	Driver string
	// Subnet, IPRange and Gateway are IPv4; empty when the network has none,
	// such as host, or no IP range.
	Subnet  string
	IPRange string
	Gateway string
	IPv6    bool
	// The IPv6 fields are listed only for a network with IPv6 on.
	IPv6Subnet  *string
	IPv6IPRange *string
	IPv6Gateway *string
	// Containers are the names of the containers connected to it.
	Containers []string
}

// Networks returns every Docker network, sorted by name. The reply has no
// total, so the array itself must be there.
func Networks(ctx context.Context, c *client.Client) ([]Network, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodNetworkList, client.Params{}, &data); err != nil {
		return nil, err
	}

	raw, ok := data["network"]
	if !ok {
		return nil, unexpected(MethodNetworkList, "the reply has no network list")
	}

	items, err := dsm.DecodeArray(MethodNetworkList, raw)
	if err != nil {
		return nil, err
	}

	networks := make([]Network, 0, len(items))

	for _, o := range items {
		n, err := decodeNetwork(o)
		if err != nil {
			return nil, err
		}

		networks = append(networks, n)
	}

	slices.SortFunc(networks, func(a, b Network) int { return strings.Compare(a.Name, b.Name) })

	return networks, nil
}

// decodeNetwork reads one item of the network list. What the provider connects
// and disconnects is decided from the members, so a member list that does not
// decode is an error; null is none.
func decodeNetwork(o dsm.Object) (Network, error) {
	id, name := o.String("id"), o.String("name")
	if id == nil || *id == "" || name == nil || *name == "" {
		return Network{}, unexpected(MethodNetworkList, "a network lacks its id or name")
	}

	n := Network{
		ID: *id, Name: *name, Driver: dsm.Deref(o.String("driver")), Subnet: dsm.Deref(o.String("subnet")), IPRange: dsm.Deref(o.String("iprange")),
		Gateway: dsm.Deref(o.String("gateway")), IPv6: dsm.IsTrue(o.Bool("enable_ipv6")),
		IPv6Subnet: o.String("ipv6_subnet"), IPv6IPRange: o.String("ipv6_iprange"), IPv6Gateway: o.String("ipv6_gateway"),
	}

	if raw, ok := o["containers"]; ok {
		if err := json.Unmarshal(raw, &n.Containers); err != nil {
			return Network{}, unexpected(MethodNetworkList, "a network's containers are not a list of strings")
		}
	}

	slices.Sort(n.Containers)

	return n, nil
}

// FindNetwork returns the network named exactly name, or found=false when the
// list does not contain it.
func FindNetwork(ctx context.Context, c *client.Client, name string) (Network, bool, error) {
	networks, err := Networks(ctx, c)
	if err != nil {
		return Network{}, false, err
	}

	for _, n := range networks {
		if n.Name == name {
			return n, true, nil
		}
	}

	return Network{}, false, nil
}

// NetworkNames returns every network name.
func NetworkNames(ctx context.Context, c *client.Client) ([]string, error) {
	networks, err := Networks(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(networks))
	for _, n := range networks {
		names = append(names, n.Name)
	}

	return names, nil
}

// NetworkSpec is what a new bridge network gets. Without Subnet (and
// Gateway, which DSM needs with it), Docker picks a subnet itself. IPRange
// limits the addresses Docker hands out within Subnet. The IPv6 fields are
// sent only with IPv6.
type NetworkSpec struct {
	Name, Subnet, IPRange, Gateway       string
	IPv6                                 bool
	IPv6Subnet, IPv6IPRange, IPv6Gateway string
}

// CreateNetwork creates a bridge network. DSM answers CodeNetworkExists for a
// name in use and CodeNetworkOverlap for a subnet that overlaps another
// network's.
func CreateNetwork(ctx context.Context, c *client.Client, spec NetworkSpec) error {
	p := client.Params{
		"name":               spec.Name,
		"enable_ipv6":        spec.IPv6,
		"disable_masquerade": false,
	}

	if spec.Subnet != "" {
		p["subnet"], p["iprange"], p["gateway"] = spec.Subnet, spec.IPRange, spec.Gateway
	}

	if spec.IPv6 {
		p["ipv6_subnet"], p["ipv6_iprange"], p["ipv6_gateway"] = spec.IPv6Subnet, spec.IPv6IPRange, spec.IPv6Gateway
	}

	return c.Call(ctx, MethodNetworkCreate, p, nil)
}

// SetNetworkContainers makes containers the network's complete member list:
// DSM connects and disconnects containers to match. DSM answers
// CodeNetworkMembership when it could not move every container, and applies the
// rest. The write guard checks the names the request carries; while it is on,
// the members the list leaves out, which DSM disconnects, are read first and
// must pass it too.
func SetNetworkContainers(ctx context.Context, c *client.Client, name string, containers []string) error {
	if containers == nil {
		containers = []string{}
	}

	if c.WriteGuarded() {
		current, _, err := FindNetwork(ctx, c, name)
		if err != nil {
			return err
		}

		for _, m := range current.Containers {
			if !slices.Contains(containers, m) && !c.WriteAdmitsName(m) {
				return &client.RequestError{API: MethodNetworkSet.API, Method: MethodNetworkSet.Name,
					What: fmt.Sprintf("write guard: the set would disconnect container %q, whose name lacks the write prefix; "+
						"refusing to send while SYNOLOGY_ACC_WRITE_PREFIX, the acceptance tests' setting, is set", m)}
			}
		}
	}

	return c.Call(ctx, MethodNetworkSet, client.Params{"networkName": name, "containers": containers}, nil)
}

// RemoveError is a network DSM did not remove: remove succeeds as a call
// and lists the networks Docker refused, with Docker's HTTP status.
type RemoveError struct {
	Network string
	Status  int
}

func (e *RemoveError) Error() string {
	switch e.Status {
	case 404:
		return fmt.Sprintf("Docker has no network %q", e.Network)
	case 403, 409:
		return fmt.Sprintf("Docker refused to remove network %q (HTTP %d), for example because containers are connected to it or it is one of Docker's own", e.Network, e.Status)
	default:
		return fmt.Sprintf("Docker refused to remove network %q (HTTP %d)", e.Network, e.Status)
	}
}

// SafeError marks the message as fit to show: it holds a name and a status.
func (e *RemoveError) SafeError() {}

// NotFound reports Docker's answer for a network that does not exist.
func (e *RemoveError) NotFound() bool { return e.Status == 404 }

// RemoveNetwork removes the network named name. A network DSM did not remove
// is a RemoveError; Docker refuses one that containers are connected to.
func RemoveNetwork(ctx context.Context, c *client.Client, name string) error {
	var data json.RawMessage

	if err := c.Call(ctx, MethodNetworkRemove, client.Params{"networks": []map[string]string{{"name": name}}}, &data); err != nil {
		return err
	}

	var reply struct {
		Failed *[]struct {
			Network    string `json:"network"`
			StatusCode int    `json:"statusCode"`
		} `json:"failed"`
	}

	if err := json.Unmarshal(data, &reply); err != nil || reply.Failed == nil {
		return unexpected(MethodNetworkRemove, "the reply has no failed list")
	}

	for _, f := range *reply.Failed {
		if f.Network == name || len(*reply.Failed) == 1 {
			return &RemoveError{Network: name, Status: f.StatusCode}
		}
	}

	return nil
}

func unexpected(m client.Method, what string) error {
	return &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: what}
}

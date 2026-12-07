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

// BuiltinNetwork reports the networks Docker makes itself, which no one may
// create, change or delete.
func BuiltinNetwork(name string) bool {
	return name == "bridge" || name == "host" || name == "none"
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
		id, name := o.String("id"), o.String("name")
		if id == nil || *id == "" || name == nil || *name == "" {
			return nil, unexpected(MethodNetworkList, "a network lacks its id or name")
		}

		n := Network{
			ID: *id, Name: *name, Driver: str(o.String("driver")), Subnet: str(o.String("subnet")), IPRange: str(o.String("iprange")),
			Gateway: str(o.String("gateway")), IPv6: truth(o.Bool("enable_ipv6")),
			IPv6Subnet: o.String("ipv6_subnet"), IPv6IPRange: o.String("ipv6_iprange"), IPv6Gateway: o.String("ipv6_gateway"),
		}

		if raw, ok := o["containers"]; ok {
			_ = json.Unmarshal(raw, &n.Containers)
		}

		slices.Sort(n.Containers)
		networks = append(networks, n)
	}

	slices.SortFunc(networks, func(a, b Network) int { return strings.Compare(a.Name, b.Name) })

	return networks, nil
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

// MembershipError is a set DSM could not apply to every container: it names
// the containers it failed to connect or disconnect.
type MembershipError struct {
	Network         string
	Connect, Detach []string
}

func (e *MembershipError) Error() string {
	var parts []string
	if len(e.Connect) > 0 {
		parts = append(parts, "could not connect "+strings.Join(e.Connect, ", "))
	}

	if len(e.Detach) > 0 {
		parts = append(parts, "could not disconnect "+strings.Join(e.Detach, ", "))
	}

	return fmt.Sprintf("DSM %s on Docker network %q", strings.Join(parts, " and "), e.Network)
}

// SafeError marks the message as fit to show: it holds container names only.
func (e *MembershipError) SafeError() {}

// SetNetworkContainers makes containers the network's complete member list:
// DSM connects and disconnects containers to match. A container DSM could
// not move is reported as a MembershipError. The write guard checks the names
// the request carries; the members the list leaves out, which DSM
// disconnects, are read first and must pass the guard too.
func SetNetworkContainers(ctx context.Context, c *client.Client, name string, containers []string) error {
	if containers == nil {
		containers = []string{}
	}

	current, _, err := FindNetwork(ctx, c, name)
	if err != nil {
		return err
	}

	for _, m := range current.Containers {
		if !slices.Contains(containers, m) && !c.WriteAdmitsName(m) {
			return &client.RequestError{API: MethodNetworkSet.API, Method: MethodNetworkSet.Name,
				What: fmt.Sprintf("write guard: the set would disconnect container %q, whose name lacks the write prefix; refusing to send", m)}
		}
	}

	var data json.RawMessage

	if err := c.Call(ctx, MethodNetworkSet, client.Params{"networkName": name, "containers": containers}, &data); err != nil {
		return err
	}

	var reply struct {
		AddFailed    []json.RawMessage `json:"add_failed"`
		RemoveFailed []json.RawMessage `json:"remove_failed"`
	}

	if len(data) > 0 {
		_ = json.Unmarshal(data, &reply)
	}

	if len(reply.AddFailed) == 0 && len(reply.RemoveFailed) == 0 {
		return nil
	}

	return &MembershipError{Network: name, Connect: failedNames(reply.AddFailed), Detach: failedNames(reply.RemoveFailed)}
}

// failedNames reads the names of a set's failed lists, whose items are
// {container, statusCode, errMsg} objects; a name or {name} is read too.
func failedNames(items []json.RawMessage) []string {
	out := make([]string, 0, len(items))

	for _, raw := range items {
		var name string
		if json.Unmarshal(raw, &name) == nil {
			out = append(out, name)
			continue
		}

		var o struct {
			Container string `json:"container"`
			Name      string `json:"name"`
		}

		switch {
		case json.Unmarshal(raw, &o) != nil:
			out = append(out, "(unnamed)")
		case o.Container != "":
			out = append(out, o.Container)
		case o.Name != "":
			out = append(out, o.Name)
		default:
			out = append(out, "(unnamed)")
		}
	}

	return out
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
		return fmt.Sprintf("Docker refused to remove network %q (HTTP %d): containers are still connected to it", e.Network, e.Status)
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

func str(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

func truth(p *bool) bool {
	return p != nil && *p
}

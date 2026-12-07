package network

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Interface is one network interface. Name is always set; other fields DSM
// did not return are nil. Gateway, DNS, MTU, VLANID and IPv6 come from the
// Ethernet list and are nil (empty) for interfaces it does not list, such as
// PPPoE; MAC comes from the system's network summary.
type Interface struct {
	Name    string
	Type    *string
	Status  *string
	IPv4    *string
	Netmask *string
	DHCP    *bool
	// Speed is the link speed in Mbit/s as DSM reports it; 0 when unknown.
	Speed   *int64
	Gateway *string
	DNS     *string
	MTU     *int64
	// VLANID is nil unless the interface has VLAN tagging on.
	VLANID *int64
	IPv6   []string
	MAC    *string
}

// Bond is one link aggregation. Name is always set.
type Bond struct {
	Name    string
	Status  *string
	IPv4    *string
	Netmask *string
	DHCP    *bool
	// Mode is DSM's bond mode, as text.
	Mode *string
	// Members are the bond's ports, sorted.
	Members []string
}

// call reads m's reply data.
func call(ctx context.Context, c *client.Client, m client.Method, p client.Params) (json.RawMessage, error) {
	var data json.RawMessage
	if err := c.Call(ctx, m, p, &data); err != nil {
		return nil, err
	}

	return data, nil
}

// named returns the items' ifname (or id) fields; an item without one fails
// the read, because the lists are joined by name.
func named(m client.Method, items []dsm.Object, key string) (map[string]dsm.Object, []string, error) {
	byName := make(map[string]dsm.Object, len(items))
	names := make([]string, 0, len(items))

	for _, o := range items {
		name := o.String(key)
		if name == nil || *name == "" {
			return nil, nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "an interface lacks its name"}
		}

		if _, dup := byName[*name]; dup {
			return nil, nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "an interface is listed twice"}
		}

		byName[*name] = o
		names = append(names, *name)
	}

	return byName, names, nil
}

// Interfaces returns every interface DSM lists, sorted by name, with the
// Ethernet details and MAC addresses joined in.
func Interfaces(ctx context.Context, c *client.Client) ([]Interface, error) {
	data, err := call(ctx, c, MethodInterfaceList, client.Params{})
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodInterfaceList, data)
	if err != nil {
		return nil, err
	}

	_, names, err := named(MethodInterfaceList, items, "ifname")
	if err != nil {
		return nil, err
	}

	data, err = call(ctx, c, MethodEthernetList, client.Params{})
	if err != nil {
		return nil, err
	}

	ethernetItems, err := dsm.DecodeArray(MethodEthernetList, data)
	if err != nil {
		return nil, err
	}

	ethernet, _, err := named(MethodEthernetList, ethernetItems, "ifname")
	if err != nil {
		return nil, err
	}

	var summary struct {
		NIF []dsm.Object `json:"nif"`
	}

	if err := c.Call(ctx, MethodSystemInfo, client.Params{"type": "network"}, &summary); err != nil {
		return nil, err
	}

	macs := map[string]*string{}
	for _, o := range summary.NIF {
		if id := o.String("id"); id != nil {
			macs[*id] = o.String("mac")
		}
	}

	out := make([]Interface, 0, len(items))

	for i, o := range items {
		mac, _ := joined(macs, names[i])

		it := Interface{
			Name:    names[i],
			Type:    o.String("type"),
			Status:  o.String("status"),
			IPv4:    o.String("ip"),
			Netmask: o.String("mask"),
			DHCP:    o.Bool("use_dhcp"),
			Speed:   o.Int("speed"),
			MAC:     mac,
		}

		if e, ok := joined(ethernet, names[i]); ok {
			it.Gateway = e.String("gateway")
			it.DNS = e.String("dns")
			it.MTU = e.Int("mtu")

			if vlan := e.Bool("enable_vlan"); vlan != nil && *vlan {
				it.VLANID = e.Int("vlan_id")
			}

			it.IPv6 = ipv6(e["ipv6"])
		}

		out = append(out, it)
	}

	slices.SortFunc(out, func(a, b Interface) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// ovsPrefix starts the name of an interface Open vSwitch bridges: with Open
// vSwitch on, the interface list names eth0 ovs_eth0, and DSM's own UI strips
// the prefix to name the port it bridges (as SAN Manager does for its network
// portals).
const ovsPrefix = "ovs_"

// joined returns the entry of m for the interface name, or, failing that,
// for the same port named with or without the Open vSwitch prefix.
func joined[T any](m map[string]T, name string) (T, bool) {
	if v, ok := m[name]; ok {
		return v, true
	}

	other := ovsPrefix + name
	if port, ok := strings.CutPrefix(name, ovsPrefix); ok {
		other = port
	}

	v, ok := m[other]

	return v, ok
}

// ipv6 reads an interface's IPv6 addresses: strings as they are, or objects
// as addr/prefix_length. DSM 7.4.1 has only been seen answering an empty
// list, so the item form is read leniently.
func ipv6(raw json.RawMessage) []string {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}

	out := []string{}

	for _, item := range items {
		var s string
		if json.Unmarshal(item, &s) == nil {
			if s != "" {
				out = append(out, s)
			}

			continue
		}

		var o dsm.Object
		if json.Unmarshal(item, &o) != nil || o == nil {
			continue
		}

		addr := o.String("addr")
		if addr == nil || *addr == "" {
			continue
		}

		if prefix := o.Int("prefix_length"); prefix != nil {
			out = append(out, *addr+"/"+strconv.FormatInt(*prefix, 10))
		} else {
			out = append(out, *addr)
		}
	}

	return out
}

// Bonds returns every bond DSM lists, sorted by name.
func Bonds(ctx context.Context, c *client.Client) ([]Bond, error) {
	data, err := call(ctx, c, MethodBondList, client.Params{})
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodBondList, data)
	if err != nil {
		return nil, err
	}

	_, names, err := named(MethodBondList, items, "ifname")
	if err != nil {
		return nil, err
	}

	out := make([]Bond, 0, len(items))

	for i, o := range items {
		b := Bond{
			Name:    names[i],
			Status:  o.String("status"),
			IPv4:    o.String("ip"),
			Netmask: o.String("mask"),
			DHCP:    o.Bool("use_dhcp"),
			Mode:    text(o, "mode"),
			Members: members(o["slaves"]),
		}

		out = append(out, b)
	}

	slices.SortFunc(out, func(a, b Bond) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// text reads a field that may be a string or a number, as text.
func text(o dsm.Object, key string) *string {
	if s := o.String(key); s != nil {
		return s
	}

	if n := o.Int(key); n != nil {
		s := strconv.FormatInt(*n, 10)
		return &s
	}

	return nil
}

// members reads a bond's member ports: names, or objects with an ifname.
func members(raw json.RawMessage) []string {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return []string{}
	}

	out := []string{}

	for _, item := range items {
		var s string
		if json.Unmarshal(item, &s) == nil {
			out = append(out, s)
			continue
		}

		var o dsm.Object
		if json.Unmarshal(item, &o) == nil && o != nil {
			if name := o.String("ifname"); name != nil {
				out = append(out, *name)
			}
		}
	}

	slices.Sort(out)

	return out
}

// OpenVSwitch reports whether Open vSwitch is on.
func OpenVSwitch(ctx context.Context, c *client.Client) (bool, error) {
	var data struct {
		Enabled *bool `json:"enable_ovs"`
	}

	if err := c.Call(ctx, MethodOVSGet, client.Params{}, &data); err != nil {
		return false, err
	}

	if data.Enabled == nil {
		return false, &client.UnexpectedReplyError{API: MethodOVSGet.API, Method: MethodOVSGet.Name, What: "the reply has no enable_ovs"}
	}

	return *data.Enabled, nil
}

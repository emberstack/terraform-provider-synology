package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Network interfaces (SYNO.Core.Network.Interface, .Ethernet, .Bond, .OVS and
// the network part of SYNO.Core.System info), read only. The fake starts as a
// virtual DSM does: one connected Ethernet port, eth0, a disconnected PPPoE
// interface, no bonds and Open vSwitch off. Tests add bonds and change ports
// with the helpers below.

type networkState struct {
	// interfaces are Interface list items, ethernet Ethernet list items, by
	// name; bonds Bond list items.
	interfaces []map[string]any
	ethernet   map[string]map[string]any
	macs       map[string]string
	bonds      []map[string]any
	ovs        bool
}

func init() {
	register(map[string]API{
		"SYNO.Core.Network.Interface": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Network.Ethernet":  {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.Network.Bond":      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.Network.OVS":       {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.System":            {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"},
	}, serveNetwork)
}

// serveNetwork answers the network APIs and SYNO.Core.System info with a
// type. System info without a type is the overview, which coresystem.go
// serves: this handler declines it, whichever family registers first.
func serveNetwork(f *Fake, w http.ResponseWriter, key, _ string, form url.Values) bool {
	if !strings.HasPrefix(key, "SYNO.Core.Network.") && (key != "SYNO.Core.System.info" || form.Get("type") == "") {
		return false
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.network(w, key, form)

	return true
}

// networkInfo returns the network state. Callers hold f.mu.
func (f *Fake) networkInfo() *networkState {
	return familyState(f, "network", func() *networkState {
		return &networkState{
			interfaces: []map[string]any{
				{"ifname": "eth0", "ip": "192.0.2.10", "mask": "255.255.255.0", "speed": 0, "status": "connected", "type": "lan", "use_dhcp": true},
				{"ifname": "pppoe", "ip": "", "mask": "", "speed": 0, "status": "disconnected", "type": "pppoe", "use_dhcp": true},
			},
			ethernet: map[string]map[string]any{
				"eth0": {
					"block": 0, "dns": "192.0.2.1", "duplex": false, "enable_ha_ip": false, "enable_vlan": false, "gateway": "192.0.2.1",
					"ha_local_ip": "", "ha_local_mask": "", "ifname": "eth0", "ip": "192.0.2.10", "ipv6": []any{}, "is_default_gateway": false,
					"is_main_ha_ip": false, "mask": "255.255.255.0", "max_supported_speed": -1, "mtu": 1500, "mtu_config": 1500, "nat": false,
					"speed": 0, "status": "connected", "type": "lan", "use_dhcp": true, "vlan_id": 0,
				},
			},
			macs:  map[string]string{"eth0": "02-00-00-00-00-01"},
			bonds: []map[string]any{},
		}
	})
}

// network serves the network APIs. Callers hold f.mu.
func (f *Fake) network(w http.ResponseWriter, key string, form url.Values) {
	s := f.networkInfo()

	switch key {
	case "SYNO.Core.Network.Interface.list":
		replyOK(w, s.interfaces)
	case "SYNO.Core.Network.Ethernet.list":
		if form.Get("version") != "2" {
			f.t.Errorf("dsmfake: %s v%s; the provider reads v2", key, form.Get("version"))
		}

		out := []map[string]any{}
		for _, name := range slices.Sorted(maps.Keys(s.ethernet)) {
			out = append(out, s.ethernet[name])
		}

		replyOK(w, out)
	case "SYNO.Core.Network.Bond.list":
		replyOK(w, s.bonds)
	case "SYNO.Core.Network.OVS.get":
		replyOK(w, map[string]any{"enable_ovs": s.ovs})
	case "SYNO.Core.System.info":
		if typ, _ := jsonValue[string](form, "type"); typ != "network" || form.Get("version") != "1" {
			replyFail(w, 103)
			return
		}

		nif := []map[string]any{}
		for _, name := range slices.Sorted(maps.Keys(s.macs)) {
			nif = append(nif, map[string]any{"id": name, "mac": s.macs[name]})
		}

		replyOK(w, map[string]any{"nif": nif})
	default:
		replyFail(w, 103)
	}
}

// AddBond adds a bond, an item of SYNO.Core.Network.Bond list, and lists it
// as an interface too. The item shape is unrecorded: DSM 7.4.1 on a virtual
// DSM has no bonds.
func (f *Fake) AddBond(bond map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.networkInfo()
	s.bonds = append(s.bonds, bond)
	s.interfaces = append(s.interfaces, map[string]any{
		"ifname": bond["ifname"], "ip": bond["ip"], "mask": bond["mask"], "speed": 0, "status": bond["status"], "type": "lan", "use_dhcp": bond["use_dhcp"],
	})
}

// SetEthernet changes keys of an Ethernet port's Ethernet list item, such as
// enable_vlan, vlan_id or ipv6.
func (f *Fake) SetEthernet(name string, keys map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	maps.Copy(f.networkInfo().ethernet[name], keys)
}

// RenameInterface renames an interface of the Interface list only, as DSM
// with Open vSwitch on lists eth0 as the bridge ovs_eth0 while the Ethernet
// list and the network summary keep eth0. This is modelled on DSM's UI code;
// a virtual DSM cannot turn Open vSwitch on, so it is unrecorded.
func (f *Fake) RenameInterface(name, to string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, it := range f.networkInfo().interfaces {
		if it["ifname"] == name {
			it["ifname"] = to
		}
	}
}

// SetOpenVSwitch turns Open vSwitch on or off.
func (f *Fake) SetOpenVSwitch(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.networkInfo().ovs = on
}

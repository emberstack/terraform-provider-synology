package security

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Firewall is the firewall's state.
type Firewall struct {
	Enabled *bool
	// Profile is the profile in force.
	Profile *string
	// PortCheck reports whether DSM checks the firewall when a service's
	// ports change (Firewall.Conf enable_port_check).
	PortCheck *bool
}

// GetFirewall reads the firewall's state.
func GetFirewall(ctx context.Context, c *client.Client) (Firewall, error) {
	var fw, conf dsm.Object

	if err := c.Call(ctx, MethodFirewallGet, client.Params{}, &fw); err != nil {
		return Firewall{}, err
	}

	if err := c.Call(ctx, MethodFirewallConfGet, client.Params{}, &conf); err != nil {
		return Firewall{}, err
	}

	return Firewall{Enabled: fw.Bool("enable_firewall"), Profile: fw.String("profile_name"), PortCheck: conf.Bool("enable_port_check")}, nil
}

// stringList reads the array of strings under key of a reply of m. A missing
// or null array is an error, never an empty list.
func stringList(m client.Method, data json.RawMessage, key string) ([]string, error) {
	var top dsm.Object
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply is not an object"}
	}

	raw, ok := top[key]

	var out []string
	if !ok || json.Unmarshal(raw, &out) != nil || out == nil {
		return nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply has no " + key + " list of strings"}
	}

	slices.Sort(out)

	return out, nil
}

// ProfileNames returns the firewall profiles' names, sorted.
func ProfileNames(ctx context.Context, c *client.Client) ([]string, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodProfileList, client.Params{}, &data); err != nil {
		return nil, err
	}

	return stringList(MethodProfileList, data, "profile_names")
}

// AdapterNames returns the names the firewall keys rules by: global, the
// interfaces and vpn, sorted.
func AdapterNames(ctx context.Context, c *client.Client) ([]string, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodAdapterList, client.Params{}, &data); err != nil {
		return nil, err
	}

	return stringList(MethodAdapterList, data, "adapter_names")
}

// Rule is one firewall rule. A field DSM did not return is nil.
type Rule struct {
	Name          *string
	Enabled       *bool
	Log           *bool
	Policy        *string
	PortGroup     *string
	Ports         *string
	PortDirection *string
	Protocol      *string
	SourceGroup   *string
	Source        *string
}

// ProfileAdapter is a profile's rules for one adapter.
type ProfileAdapter struct {
	// DefaultPolicy is what happens to traffic no rule matches, such as
	// "none", "allow" or "deny".
	DefaultPolicy *string
	Rules         []Rule
}

// Profile is one firewall profile: its rules by adapter.
type Profile struct {
	Name     string
	Adapters map[string]ProfileAdapter
}

// GetProfile reads the profile name. DSM answers CodeProfileMissing for a
// profile that does not exist.
func GetProfile(ctx context.Context, c *client.Client, name string) (Profile, error) {
	var data map[string]json.RawMessage

	if err := c.Call(ctx, MethodProfileGet, client.Params{"name": name}, &data); err != nil {
		return Profile{}, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodProfileGet.API, Method: MethodProfileGet.Name, What: what}
	}

	var got string
	if err := json.Unmarshal(data["name"], &got); err != nil || got != name {
		return Profile{}, unexpected("the reply is not the profile asked for")
	}

	p := Profile{Name: name, Adapters: map[string]ProfileAdapter{}}

	for key, raw := range data {
		if key == "name" {
			continue
		}

		var adapter dsm.Object
		if err := json.Unmarshal(raw, &adapter); err != nil || adapter == nil {
			// Not an adapter: a key DSM may add, which is not echoed.
			continue
		}

		rulesRaw, ok := adapter["rules"]
		if !ok {
			continue
		}

		items, err := dsm.DecodeArray(MethodProfileGet, rulesRaw)
		if err != nil {
			return Profile{}, err
		}

		pa := ProfileAdapter{DefaultPolicy: adapter.String("policy"), Rules: make([]Rule, 0, len(items))}
		for _, o := range items {
			pa.Rules = append(pa.Rules, Rule{
				Name:          o.String("name"),
				Enabled:       o.Bool("enable"),
				Log:           o.Bool("log"),
				Policy:        o.String("policy"),
				PortGroup:     o.String("port_group"),
				Ports:         scalarString(o, "ports"),
				PortDirection: o.String("port_direction"),
				Protocol:      o.String("protocol"),
				SourceGroup:   o.String("source_ip_group"),
				Source:        scalarString(o, "source_ip"),
			})
		}

		p.Adapters[key] = pa
	}

	return p, nil
}

// scalarString reads a field DSM may send as a string, a number or a list of
// strings, as one string (a list joined with commas).
func scalarString(o dsm.Object, key string) *string {
	if s := o.String(key); s != nil {
		return s
	}

	if n := o.Int(key); n != nil {
		s := strconv.FormatInt(*n, 10)
		return &s
	}

	var list []string
	if raw, ok := o[key]; ok && json.Unmarshal(raw, &list) == nil && list != nil {
		s := strings.Join(list, ",")
		return &s
	}

	return nil
}

// CountryCodes returns the countries the firewall's GeoIP database knows, as
// ISO 3166 codes, sorted.
func CountryCodes(ctx context.Context, c *client.Client) ([]string, error) {
	var data struct {
		Countries *[]dsm.Object `json:"countries"`
	}

	if err := c.Call(ctx, MethodGeoipList, client.Params{}, &data); err != nil {
		return nil, err
	}

	if data.Countries == nil {
		return nil, &client.UnexpectedReplyError{API: MethodGeoipList.API, Method: MethodGeoipList.Name, What: "the reply has no countries list"}
	}

	codes := make([]string, 0, len(*data.Countries))

	for _, o := range *data.Countries {
		code := o.String("country_code")
		if code == nil || *code == "" {
			return nil, &client.UnexpectedReplyError{API: MethodGeoipList.API, Method: MethodGeoipList.Name, What: "a country lacks its code"}
		}

		codes = append(codes, *code)
	}

	slices.Sort(codes)

	return slices.Compact(codes), nil
}

// Service is one system service DSM lists in the firewall's service picker.
type Service struct {
	ID string
	// NameKey is DSM's string key for the service's display name, such as
	// "tree:leaf_ftp".
	NameKey *string
	// EnableStatus is "enabled", "disabled" or "static" (started by DSM as
	// needed).
	EnableStatus *string
	// ActiveStatus is "active" or "inactive".
	ActiveStatus *string
}

// Port is one entry of DSM's port table: the ports a service or application
// listens on.
type Port struct {
	ID          string
	Name        *string
	Description *string
	Protocol    *string
	// Destination and Source are port numbers or ranges ("3240-3259").
	Destination []string
	Source      []string
}

// Services returns DSM's system services, sorted by id.
func Services(ctx context.Context, c *client.Client) ([]Service, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodServiceGet, client.Params{"additional": []string{"active_status"}}, &data); err != nil {
		return nil, err
	}

	var top dsm.Object
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, &client.UnexpectedReplyError{API: MethodServiceGet.API, Method: MethodServiceGet.Name, What: "the reply is not an object"}
	}

	items, err := dsm.DecodeArray(MethodServiceGet, top["service"])
	if err != nil {
		return nil, err
	}

	out := make([]Service, 0, len(items))

	for _, o := range items {
		id := o.String("service_id")
		if id == nil || *id == "" {
			return nil, &client.UnexpectedReplyError{API: MethodServiceGet.API, Method: MethodServiceGet.Name, What: "a service lacks its service_id"}
		}

		s := Service{ID: *id, NameKey: o.String("display_name_section_key"), EnableStatus: o.String("enable_status")}

		var additional dsm.Object
		if raw, ok := o["additional"]; ok && json.Unmarshal(raw, &additional) == nil && additional != nil {
			s.ActiveStatus = additional.String("active_status")
		}

		out = append(out, s)
	}

	slices.SortFunc(out, func(a, b Service) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}

// Ports returns DSM's port table, sorted by id.
func Ports(ctx context.Context, c *client.Client) ([]Port, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodPortInfoLoad, client.Params{}, &data); err != nil {
		return nil, err
	}

	var top dsm.Object
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, &client.UnexpectedReplyError{API: MethodPortInfoLoad.API, Method: MethodPortInfoLoad.Name, What: "the reply is not an object"}
	}

	items, err := dsm.DecodeArray(MethodPortInfoLoad, top["port_info"])
	if err != nil {
		return nil, err
	}

	out := make([]Port, 0, len(items))

	for _, o := range items {
		id := o.String("port_id")
		if id == nil || *id == "" {
			return nil, &client.UnexpectedReplyError{API: MethodPortInfoLoad.API, Method: MethodPortInfoLoad.Name, What: "a port entry lacks its port_id"}
		}

		out = append(out, Port{
			ID: *id, Name: o.String("name"), Description: o.String("desc"), Protocol: o.String("protocol"),
			Destination: stringsOf(o, "dst_port"), Source: stringsOf(o, "src_port"),
		})
	}

	slices.SortFunc(out, func(a, b Port) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}

// stringsOf reads a list of strings; absent, null or not a list reads as nil.
func stringsOf(o dsm.Object, key string) []string {
	var list []string
	if raw, ok := o[key]; ok {
		_ = json.Unmarshal(raw, &list)
	}

	return list
}

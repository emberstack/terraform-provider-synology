package appportal

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The protocols of a rule's source and destination, as DSM numbers them.
const (
	ProtocolHTTP  = 0
	ProtocolHTTPS = 1
)

// The HTTP versions DSM speaks to a destination, as it numbers them.
const (
	HTTPVersion10 = 0
	HTTPVersion11 = 1
)

// Endpoint is a rule's source or destination. A nil Host on a source is any
// host.
type Endpoint struct {
	Protocol int64
	Host     *string
	Port     int64
}

// Header is a custom header DSM sets on proxied requests.
type Header struct {
	Name  string
	Value string
}

// Rule is one reverse proxy rule.
type Rule struct {
	// UUID is DSM's id; empty for a rule not created yet.
	UUID        string
	Description string
	Source      Endpoint
	Destination Endpoint
	// HSTS is the source's HTTPS HSTS flag.
	HSTS bool
	// Profile is the access control profile's UUID, or nil.
	Profile        *string
	Headers        []Header
	ConnectTimeout int64
	ReadTimeout    int64
	SendTimeout    int64
	HTTPVersion    int64
	// InterceptErrors makes DSM show its own error pages instead of the
	// destination's.
	InterceptErrors bool

	// raw is the entry as DSM listed it, so an update keeps keys the model
	// does not hold.
	raw map[string]any
}

// SameSource reports whether r's source is host and port exactly, as DSM
// compares sources (case-sensitively).
func (r Rule) SameSource(host *string, port int64) bool {
	if r.Source.Port != port {
		return false
	}

	if r.Source.Host == nil || host == nil {
		return r.Source.Host == nil && host == nil
	}

	return *r.Source.Host == *host
}

// Profile is one access control profile.
type Profile struct {
	UUID  string
	Name  string
	Rules []AccessRule
}

// AccessRule allows or denies one address, applied top to bottom.
type AccessRule struct {
	// Address is an IP address or CIDR prefix; "" is every address.
	Address string
	Allow   bool
}

// entries reads a {entries: [...]} reply: the array must be there, every
// item an object. These lists carry no total.
func entries(m client.Method, data json.RawMessage) ([]map[string]any, error) {
	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: what}
	}

	var top struct {
		Entries json.RawMessage `json:"entries"`
	}

	if err := json.Unmarshal(data, &top); err != nil {
		return nil, unexpected("the reply is not an object")
	}

	if len(top.Entries) == 0 || bytes.Equal(bytes.TrimSpace(top.Entries), []byte("null")) {
		return nil, unexpected("the reply has no entries array")
	}

	dec := json.NewDecoder(bytes.NewReader(top.Entries))
	dec.UseNumber()

	var items []map[string]any
	if err := dec.Decode(&items); err != nil {
		return nil, unexpected("the reply's entries is not an array of objects")
	}

	for _, item := range items {
		if item == nil {
			return nil, unexpected("the reply's entries holds an item that is not an object")
		}
	}

	return items, nil
}

func str(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func num(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}

	i, err := n.Int64()

	return i, err == nil
}

func object(v any) map[string]any {
	o, _ := v.(map[string]any)
	return o
}

func endpoint(o map[string]any) (Endpoint, bool) {
	if o == nil {
		return Endpoint{}, false
	}

	protocol, ok1 := num(o["protocol"])
	port, ok2 := num(o["port"])

	e := Endpoint{Protocol: protocol, Port: port}
	if host, ok := str(o["fqdn"]); ok {
		e.Host = &host
	}

	return e, ok1 && ok2
}

// decodeRule reads one listed rule. The UUID, description, source and
// destination bind state, so they must be there.
func decodeRule(m client.Method, o map[string]any) (Rule, error) {
	bad := &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "a reverse proxy rule lacks its UUID, description, source or destination"}

	id, ok1 := str(o["UUID"])
	desc, ok2 := str(o["description"])
	frontend, backend := object(o["frontend"]), object(o["backend"])
	src, ok3 := endpoint(frontend)
	dst, ok4 := endpoint(backend)

	if !ok1 || id == "" || !ok2 || !ok3 || !ok4 {
		return Rule{}, bad
	}

	r := Rule{UUID: id, Description: desc, Source: src, Destination: dst, raw: o}

	if https := object(frontend["https"]); https != nil {
		r.HSTS, _ = https["hsts"].(bool)
	}

	if acl, ok := str(frontend["acl"]); ok && acl != "" {
		r.Profile = &acl
	}

	if list, ok := o["customize_headers"].([]any); ok {
		for _, item := range list {
			h := object(item)
			name, _ := str(h["name"])
			value, _ := str(h["value"])
			r.Headers = append(r.Headers, Header{Name: name, Value: value})
		}
	}

	r.ConnectTimeout, _ = num(o["proxy_connect_timeout"])
	r.ReadTimeout, _ = num(o["proxy_read_timeout"])
	r.SendTimeout, _ = num(o["proxy_send_timeout"])
	r.HTTPVersion, _ = num(o["proxy_http_version"])
	r.InterceptErrors, _ = o["proxy_intercept_errors"].(bool)

	return r, nil
}

// Rules returns every reverse proxy rule, sorted by description, then UUID.
// Every rule read registers its UUID with the write guard under its
// description.
func Rules(ctx context.Context, c *client.Client) ([]Rule, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodRuleList, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := entries(MethodRuleList, data)
	if err != nil {
		return nil, err
	}

	rules := make([]Rule, 0, len(items))

	for _, o := range items {
		r, err := decodeRule(MethodRuleList, o)
		if err != nil {
			return nil, err
		}

		c.SeeID(RuleScope, r.UUID, r.Description)
		rules = append(rules, r)
	}

	slices.SortFunc(rules, func(a, b Rule) int {
		if d := strings.Compare(a.Description, b.Description); d != 0 {
			return d
		}

		return strings.Compare(a.UUID, b.UUID)
	})

	return rules, nil
}

// FindRule returns the rule with uuid, or found=false.
func FindRule(ctx context.Context, c *client.Client, uuid string) (Rule, bool, error) {
	rules, err := Rules(ctx, c)
	if err != nil {
		return Rule{}, false, err
	}

	for _, r := range rules {
		if r.UUID == uuid {
			return r, true, nil
		}
	}

	return Rule{}, false, nil
}

// Profiles returns every access control profile, sorted by name, then UUID.
// Every profile read registers its UUID with the write guard under its name.
func Profiles(ctx context.Context, c *client.Client) ([]Profile, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodProfileList, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := entries(MethodProfileList, data)
	if err != nil {
		return nil, err
	}

	profiles := make([]Profile, 0, len(items))

	for _, o := range items {
		id, ok1 := str(o["UUID"])
		name, ok2 := str(o["name"])

		if !ok1 || id == "" || !ok2 {
			return nil, &client.UnexpectedReplyError{API: MethodProfileList.API, Method: MethodProfileList.Name, What: "an access control profile lacks its UUID or name"}
		}

		p := Profile{UUID: id, Name: name, Rules: []AccessRule{}}

		list, _ := o["rules"].([]any)
		for _, item := range list {
			rule := object(item)
			address, _ := str(rule["address"])
			allow, _ := rule["access"].(bool)
			p.Rules = append(p.Rules, AccessRule{Address: address, Allow: allow})
		}

		c.SeeID(ProfileScope, p.UUID, p.Name)
		profiles = append(profiles, p)
	}

	slices.SortFunc(profiles, func(a, b Profile) int {
		if d := strings.Compare(a.Name, b.Name); d != 0 {
			return d
		}

		return strings.Compare(a.UUID, b.UUID)
	})

	return profiles, nil
}

// FindProfile returns the profile with uuid, or found=false.
func FindProfile(ctx context.Context, c *client.Client, uuid string) (Profile, bool, error) {
	profiles, err := Profiles(ctx, c)
	if err != nil {
		return Profile{}, false, err
	}

	for _, p := range profiles {
		if p.UUID == uuid {
			return p, true, nil
		}
	}

	return Profile{}, false, nil
}

// Application is one DSM application's login portal settings.
type Application struct {
	ID          string
	DisplayName string
	// Alias is the path DSM serves the application at, such as /file; nil
	// when none is set.
	Alias *string
	// Profile is the access control profile's UUID, or nil.
	Profile *string
	// DefaultAlias, DefaultHTTPPort and DefaultHTTPSPort are what DSM
	// suggests, from additional.default_setting.
	DefaultAlias     *string
	DefaultHTTPPort  *int64
	DefaultHTTPSPort *int64

	// raw is the object as get answered it, without additional, so a write
	// sends every key back.
	raw map[string]any
}

func decodeApplication(m client.Method, o dsm.Object) (Application, error) {
	id, name := o.String("id"), o.String("display_name")
	if id == nil || *id == "" {
		return Application{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "an application lacks its id"}
	}

	a := Application{ID: *id, DisplayName: dsmStr(name)}

	if alias := o.String("alias"); alias != nil && *alias != "" {
		a.Alias = alias
	}

	if acl := o.String("acl"); acl != nil && *acl != "" {
		a.Profile = acl
	}

	if raw, ok := o["additional"]; ok {
		var additional struct {
			Default dsm.Object `json:"default_setting"`
		}

		if json.Unmarshal(raw, &additional) == nil && additional.Default != nil {
			a.DefaultAlias = additional.Default.String("alias")
			a.DefaultHTTPPort = additional.Default.Int("http_port")
			a.DefaultHTTPSPort = additional.Default.Int("https_port")
		}
	}

	a.raw = map[string]any{}

	for key, value := range o {
		if key == "additional" {
			continue
		}

		dec := json.NewDecoder(bytes.NewReader(value))
		dec.UseNumber()

		var v any
		if err := dec.Decode(&v); err != nil {
			return Application{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "an application holds a value that is not JSON"}
		}

		a.raw[key] = v
	}

	return a, nil
}

func dsmStr(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

// Applications returns every application with a login portal, sorted by id,
// with DSM's suggested settings.
func Applications(ctx context.Context, c *client.Client) ([]Application, error) {
	var data struct {
		Portal []dsm.Object `json:"portal"`
	}

	if err := c.Call(ctx, MethodPortalList, client.Params{"additional": []string{"default_setting"}}, &data); err != nil {
		return nil, err
	}

	if data.Portal == nil {
		return nil, &client.UnexpectedReplyError{API: MethodPortalList.API, Method: MethodPortalList.Name, What: "the reply has no portal array"}
	}

	apps := make([]Application, 0, len(data.Portal))

	for _, o := range data.Portal {
		a, err := decodeApplication(MethodPortalList, o)
		if err != nil {
			return nil, err
		}

		apps = append(apps, a)
	}

	slices.SortFunc(apps, func(a, b Application) int { return strings.Compare(a.ID, b.ID) })

	return apps, nil
}

// GetApplication returns the application id with its settings.
func GetApplication(ctx context.Context, c *client.Client, id string) (Application, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodPortalGet, client.Params{"id": id, "additional": []string{"default_setting"}}, &data); err != nil {
		return Application{}, err
	}

	a, err := decodeApplication(MethodPortalGet, data)
	if err != nil {
		return Application{}, err
	}

	if a.ID != id {
		return Application{}, &client.UnexpectedReplyError{API: MethodPortalGet.API, Method: MethodPortalGet.Name, What: "the reply is not the application asked for"}
	}

	return a, nil
}

// Options are the login portal's own options.
type Options struct {
	ShowTitleBar *bool
}

// GetOptions reads the login portal options.
func GetOptions(ctx context.Context, c *client.Client) (Options, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodConfigGet, client.Params{}, &data); err != nil {
		return Options{}, err
	}

	o := Options{ShowTitleBar: data.Bool("show_titlebar")}
	if o.ShowTitleBar == nil {
		return Options{}, &client.UnexpectedReplyError{API: MethodConfigGet.API, Method: MethodConfigGet.Name, What: "the reply has no show_titlebar"}
	}

	return o, nil
}

// cloneRaw copies a listed object one level deep, and its frontend, so an
// overlay never changes the list it came from.
func cloneRaw(raw map[string]any) map[string]any {
	out := maps.Clone(raw)
	if out == nil {
		out = map[string]any{}
	}

	if frontend := object(out["frontend"]); frontend != nil {
		f := maps.Clone(frontend)
		if https := object(f["https"]); https != nil {
			f["https"] = maps.Clone(https)
		}

		out["frontend"] = f
	}

	if backend := object(out["backend"]); backend != nil {
		out["backend"] = maps.Clone(backend)
	}

	return out
}

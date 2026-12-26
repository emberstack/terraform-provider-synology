package client

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Check is one write-guard rule: which values of a request it looks at and
// what each must be.
type Check struct {
	// Param is the top-level parameter.
	Param string
	// At selects values inside the parameter's JSON value: dot-separated
	// object keys, where "key[]" or "[]" steps into every item of a list,
	// such as "entry.description", "[]", "[].name" or "rules[].path". Empty
	// selects the value itself.
	At string
	// Is is what every selected value must be.
	Is CheckKind
	// Depth is, for NAS and real paths, the minimum number of segments
	// counted from the shared folder, which is the first: 1 admits the
	// shared folder itself, 2 only what lies inside it. Zero means 1.
	Depth int
	// Scope is, for IsSeenID, the scope ids were seen in; the method's API
	// when empty.
	Scope string
	// Class is, for IsAllowed, the allow-list the values must be in, such as
	// "image" or "package".
	Class string
	// Optional lets a missing parameter, a selection that matches nothing and
	// empty strings pass, for settings that may name nothing.
	Optional bool
}

// CheckKind is what a write-guard check wants every selected value to be.
type CheckKind int

const (
	// IsName: a name that starts with the write prefix.
	IsName CheckKind = iota + 1
	// IsNASPath: a clean, absolute NAS path (/share/...), at least Depth
	// segments deep, in a shared folder whose name has the prefix.
	IsNASPath
	// IsRealPath: a path on a volume (/volumeN/share/...), at least Depth
	// segments deep below the volume, in a shared folder whose name has the
	// prefix.
	IsRealPath
	// IsLeaf: a single file or folder name. It does not identify the object
	// a write changes, so it never stands alone.
	IsLeaf
	// IsSeenID: an id SeeID registered, in Scope, on an object whose name has
	// the prefix.
	IsSeenID
	// IsAllowed: a name in the allow-list for Class (Config.WriteAllow).
	IsAllowed
	// IsDocAddress: an IP address or CIDR prefix wholly inside a
	// documentation range: 192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24 or
	// 2001:db8::/32.
	IsDocAddress
)

func (k CheckKind) String() string {
	switch k {
	case IsName:
		return "name"
	case IsNASPath:
		return "NAS path"
	case IsRealPath:
		return "volume path"
	case IsLeaf:
		return "leaf name"
	case IsSeenID:
		return "id"
	case IsAllowed:
		return "allow-listed name"
	case IsDocAddress:
		return "address"
	default:
		return "unknown check"
	}
}

// docRanges are the address blocks reserved for documentation (RFC 5737,
// RFC 3849): no real host answers there.
var docRanges = []netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("2001:db8::/32"),
}

var volumeSegment = regexp.MustCompile(`^volume[0-9]+$`)

// WriteGuarded reports whether a write prefix is set, so the write guard is
// on. A dsm package that reads DSM only to run CheckWrite skips the read when
// it is off.
func (c *Client) WriteGuarded() bool {
	return c.writePrefix != ""
}

// guardWrite enforces WritePrefix: every check of m must pass for p. Settings
// writes also need WriteSettings, and run their checks too. It fails closed: a
// write that is not a settings write and has no check identifying its object
// is refused, as is a value a check cannot read.
func (c *Client) guardWrite(m Method, p Params) error {
	if !c.WriteGuarded() || m.Kind != KindWrite {
		return nil
	}

	refuse := func(what string) error {
		return &RequestError{API: m.API, Method: m.Name, What: "write guard: " + what + "; refusing to send while SYNOLOGY_ACC_WRITE_PREFIX, the acceptance tests' setting, is set"}
	}

	if m.Settings && !c.writeSettings {
		return refuse("settings writes are not allowed on this DSM")
	}

	identified := false

	for _, check := range m.Checks {
		if !check.Optional && check.Is != IsLeaf {
			identified = true
		}

		if why := c.runCheck(m, check, p); why != "" {
			return refuse(why)
		}
	}

	if !m.Settings && !identified {
		return refuse("the method names no target parameter")
	}

	return nil
}

// checkWhere names the value check reads: its parameter, and the selector
// within it.
func checkWhere(check Check) string {
	if check.At != "" {
		return strconv.Quote(check.At) + " in parameter " + strconv.Quote(check.Param)
	}

	return strconv.Quote(check.Param)
}

// runCheck returns why check refuses p, or "".
func (c *Client) runCheck(m Method, check Check, p Params) string {
	where := checkWhere(check)

	raw, present := p[check.Param]
	if !present || raw == nil {
		if check.Optional {
			return ""
		}

		return "parameter " + strconv.Quote(check.Param) + " is missing"
	}

	values, why := selectValues(raw, check.At, check.Optional)
	if why != "" {
		return where + " " + why
	}

	if check.Optional {
		kept := values[:0]
		for _, v := range values {
			if v != "" {
				kept = append(kept, v)
			}
		}

		values = kept
	}

	if len(values) == 0 {
		if check.Optional {
			return ""
		}

		return where + " selects nothing"
	}

	for _, v := range values {
		if why := c.checkValue(m, check, v); why != "" {
			return why
		}
	}

	return ""
}

// checkValue returns why v is not what check wants, or "".
func (c *Client) checkValue(m Method, check Check, v string) string {
	switch check.Is {
	case IsName:
		if !strings.HasPrefix(v, c.writePrefix) {
			return "target " + strconv.Quote(v) + " does not start with " + strconv.Quote(c.writePrefix)
		}
	case IsNASPath:
		if why := c.checkGuardedPath(v, check.Depth); why != "" {
			return "path " + strconv.Quote(v) + " " + why
		}
	case IsRealPath:
		if why := c.checkRealPath(v, check.Depth); why != "" {
			return "path " + strconv.Quote(v) + " " + why
		}
	case IsLeaf:
		if why := leafProblem(v); why != "" {
			return "leaf " + strconv.Quote(v) + " " + why
		}
	case IsSeenID:
		scope := check.Scope
		if scope == "" {
			scope = m.API
		}

		// An id may be a bearer secret, such as a sharing link's, and this
		// refusal is shown as it is: name where the id was, never the id.
		if !c.seenID(scope, v) {
			return "the id in " + checkWhere(check) + " was not seen on an object whose name starts with " + strconv.Quote(c.writePrefix)
		}
	case IsAllowed:
		if !allowListed(c.writeAllow[check.Class], v) {
			return strconv.Quote(v) + " is not in the write allow-list for " + strconv.Quote(check.Class)
		}
	case IsDocAddress:
		if !docAddress(v) {
			return "address " + strconv.Quote(v) + " is not inside a documentation range (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24, 2001:db8::/32)"
		}
	default:
		return "the method has a check of unknown kind"
	}

	return ""
}

// selectValues encodes v as JSON and returns the values selector at picks,
// as text: strings as they are, numbers in decimal. An object, list or
// boolean where a value is due, or a step into something that is not an
// object or list, is refused. A missing key or null is refused too, unless
// optional: then it selects nothing.
func selectValues(v any, at string, optional bool) ([]string, string) {
	raw, ok := v.(json.RawMessage)
	if !ok {
		var err error
		if raw, err = json.Marshal(v); err != nil {
			return nil, "cannot be read"
		}
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, "cannot be read"
	}

	var steps []string
	if at != "" {
		for _, part := range strings.Split(at, ".") {
			key, list := strings.CutSuffix(part, "[]")
			if key != "" {
				steps = append(steps, key)
			}

			if list {
				steps = append(steps, "[]")
			}
		}
	}

	nodes := []any{doc}

	for _, step := range steps {
		var next []any

		for _, n := range nodes {
			switch {
			case n == nil && optional:
				continue
			case n == nil:
				return nil, "holds null where the selector expects a value"
			case step == "[]":
				items, ok := n.([]any)
				if !ok {
					return nil, "is not a list where the selector expects one"
				}

				next = append(next, items...)
			default:
				obj, ok := n.(map[string]any)
				if !ok {
					return nil, "is not an object where the selector expects one"
				}

				value, ok := obj[step]
				if !ok && !optional {
					return nil, "is missing from an object it selects from"
				}

				if ok {
					next = append(next, value)
				}
			}
		}

		nodes = next
	}

	out := make([]string, 0, len(nodes))

	for _, n := range nodes {
		switch x := n.(type) {
		case nil:
			if !optional {
				return nil, "holds null where a name, path, id or address is due"
			}
		case string:
			out = append(out, x)
		case json.Number:
			out = append(out, x.String())
		default:
			return nil, "holds a list, an object or a boolean where a name, path, id or address is due"
		}
	}

	return out, ""
}

// checkGuardedPath returns why the write guard refuses nasPath, or "": it must
// be a NAS path at least depth segments deep, in a shared folder whose name has
// the prefix.
func (c *Client) checkGuardedPath(nasPath string, depth int) string {
	if why := CheckNASPath(nasPath); why != "" {
		return why
	}

	return c.checkShareSegments(NASPathSegments(nasPath), depth)
}

// checkRealPath returns why the write guard refuses p, or "": it must be a
// clean path /volumeN/share/..., at least depth segments deep below the
// volume, in a shared folder whose name has the prefix.
func (c *Client) checkRealPath(p string, depth int) string {
	if why := CheckNASPath(p); why != "" {
		return why
	}

	segments := NASPathSegments(p)
	if !volumeSegment.MatchString(segments[0]) || len(segments) < 2 {
		return "must be a path on a volume, such as /volume1/share/folder"
	}

	return c.checkShareSegments(segments[1:], depth)
}

func (c *Client) checkShareSegments(segments []string, depth int) string {
	if depth < 1 {
		depth = 1
	}

	if len(segments) < depth {
		return "is too shallow for this method"
	}

	if !strings.HasPrefix(segments[0], c.writePrefix) {
		return "does not start with " + strconv.Quote(c.writePrefix)
	}

	return ""
}

// allowListed reports whether v is an entry of list, or an entry followed by
// a tag (":tag", no further ":", "/" or "@"), as an image reference names one.
func allowListed(list []string, v string) bool {
	for _, entry := range list {
		if entry == "" {
			continue
		}

		if v == entry {
			return true
		}

		if tag, ok := strings.CutPrefix(v, entry+":"); ok && tag != "" && !strings.ContainsAny(tag, ":/@") {
			return true
		}
	}

	return false
}

// docAddress reports whether v is an address, or a CIDR prefix, wholly inside
// a documentation range.
func docAddress(v string) bool {
	var prefix netip.Prefix

	if strings.Contains(v, "/") {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return false
		}

		prefix = p
	} else {
		a, err := netip.ParseAddr(v)
		if err != nil || a.Zone() != "" {
			return false
		}

		prefix = netip.PrefixFrom(a, a.BitLen())
	}

	for _, r := range docRanges {
		if r.Addr().Is4() == prefix.Addr().Is4() && prefix.Bits() >= r.Bits() && r.Contains(prefix.Addr()) {
			return true
		}
	}

	return false
}

// CheckWrite returns the error the write guard would refuse m with p with,
// without sending anything, or nil, as always without a write prefix. A
// family whose write replaces a whole list runs it on the entries the write
// drops, which the request itself no longer names.
func (c *Client) CheckWrite(m Method, p Params) error {
	return c.guardWrite(m, p)
}

// SeeID tells the write guard that the object with this id, in scope, is named
// name. The dsm packages call it for every object they read from APIs that key
// writes by id; the guard then admits id-keyed writes to objects whose name
// has the prefix. Numeric ids are registered in decimal. It does nothing
// without a write prefix.
func (c *Client) SeeID(scope, id, name string) {
	if !c.WriteGuarded() || id == "" {
		return
	}

	c.seenMu.Lock()
	defer c.seenMu.Unlock()

	if c.seen == nil {
		c.seen = map[string]map[string]string{}
	}

	if c.seen[scope] == nil {
		c.seen[scope] = map[string]string{}
	}

	c.seen[scope][id] = name
}

func (c *Client) seenID(scope, id string) bool {
	c.seenMu.Lock()
	defer c.seenMu.Unlock()

	name, ok := c.seen[scope][id]

	return ok && strings.HasPrefix(name, c.writePrefix)
}

// WriteAdmitsName reports whether the write guard admits a write that
// changes the object named name: always without a write prefix. Families call
// it for objects a request changes without naming them, such as the members a
// complete-list set leaves out, which no check of the request can see.
func (c *Client) WriteAdmitsName(name string) bool {
	return !c.WriteGuarded() || strings.HasPrefix(name, c.writePrefix)
}

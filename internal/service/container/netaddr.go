package container

import "net/netip"

// ipFamily is IPv4 or IPv6, with what a diagnostic says about it.
type ipFamily struct {
	name string
	// example is a network of the family.
	example string
	v4      bool
}

var (
	ipv4 = ipFamily{name: "IPv4", example: "198.51.100.0/24", v4: true}
	ipv6 = ipFamily{name: "IPv6", example: "2001:db8:1::/64"}
)

// parsePrefix parses a prefix of the family. DSM keeps host bits under it as
// sent.
func (f ipFamily) parsePrefix(v string) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(v)

	return p, err == nil && p.Addr().Is4() == f.v4 && !p.Addr().Is4In6()
}

// parseAddr parses an address of the family.
func (f ipFamily) parseAddr(v string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(v)

	return a, err == nil && a.Is4() == f.v4 && a.Zone() == ""
}

// prefixWithin reports whether every address of inner lies in outer.
func prefixWithin(inner, outer netip.Prefix) bool {
	return inner.Bits() >= outer.Bits() && outer.Contains(inner.Addr())
}

// equalPrefix reports whether a and b write the same prefix.
func equalPrefix(a, b string) bool {
	pa, errA := netip.ParsePrefix(a)
	pb, errB := netip.ParsePrefix(b)

	return errA == nil && errB == nil && pa == pb
}

// equalAddr reports whether a and b write the same address.
func equalAddr(a, b string) bool {
	pa, errA := netip.ParseAddr(a)
	pb, errB := netip.ParseAddr(b)

	return errA == nil && errB == nil && pa == pb
}

package apppriv

import (
	"net/netip"
	"strings"
)

// canonicalAddress returns the form DSM stores an address entry in, and false for an
// entry that is no address: an IPv4 address or network with a dotted mask or a
// prefix length, or an IPv6 address or network with a prefix length. 0.0.0.0
// stands for every address. DSM writes IPv6 in lower case and shortened, and
// an IPv4-mapped IPv6 address as IPv4; it keeps host bits under a mask or a
// prefix, and any mask, as sent (DSM 7.4.1, probed).
func canonicalAddress(v string) (string, bool) {
	addr, mask, hasMask := strings.Cut(v, "/")

	a, err := netip.ParseAddr(addr)
	if err != nil || a.Zone() != "" {
		return "", false
	}

	if a.Is4In6() {
		if hasMask {
			return "", false
		}

		return a.Unmap().String(), true
	}

	if !hasMask {
		return a.String(), true
	}

	if a.Is6() || !strings.Contains(mask, ".") {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return "", false
		}

		return p.String(), true
	}

	m, err := netip.ParseAddr(mask)
	if err != nil || !m.Is4() {
		return "", false
	}

	// A mask is ones, then zeros.
	b := m.As4()
	bits := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])

	if (^bits)&(^bits+1) != 0 {
		return "", false
	}

	return a.String() + "/" + m.String(), true
}

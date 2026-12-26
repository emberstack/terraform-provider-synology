package kit

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// HostName is what one DSM setting takes as a host name: an IP address, or
// labels of letters, digits and inner hyphens with a dot between them. DSM does
// not judge its settings alike, so each states what else it takes.
type HostName struct {
	// MaxLength is the longest name, in bytes.
	MaxLength int
	// Underscore takes "_" wherever a letter may stand.
	Underscore bool
	// Wildcard takes "*." in front of a name.
	Wildcard bool
	// TrailingDot takes a name that ends in a dot.
	TrailingDot bool
	// Brackets takes an IP address in square brackets.
	Brackets bool
}

var hostLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)

// Problem returns why host is not a host name or IP address h takes, or "".
func (h HostName) Problem(host string) string {
	address := host
	if h.Brackets {
		address = strings.Trim(host, "[]")
	}

	if _, err := netip.ParseAddr(address); err == nil {
		return ""
	}

	if len(host) > h.MaxLength {
		return fmt.Sprintf("is longer than %d characters", h.MaxLength)
	}

	name := host
	if h.Wildcard {
		name = strings.TrimPrefix(name, "*.")
	}

	if h.TrailingDot {
		name = strings.TrimSuffix(name, ".")
	}

	if h.Underscore {
		name = strings.ReplaceAll(name, "_", "a")
	}

	for label := range strings.SplitSeq(name, ".") {
		if !hostLabel.MatchString(label) {
			return "is not a host name or IP address"
		}
	}

	return ""
}

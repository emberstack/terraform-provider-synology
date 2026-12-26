package webdsm

import (
	"strings"
	"testing"
)

// DSM takes an underscore in the external host name, which it refuses in a
// reverse proxy source; a wildcard or a trailing dot is no host to link to.
func TestExternalHost(t *testing.T) {
	t.Parallel()

	for host, ok := range map[string]bool{
		"nas.example.com":        true,
		"NAS.Example.COM":        true,
		"nas_1.example.com":      true,
		"_nas_.example.com":      true,
		"localhost":              true,
		"192.0.2.7":              true,
		"2001:db8::1":            true,
		"[2001:db8::1]":          false,
		"*.example.com":          false,
		"nas.example.com.":       false,
		"-nas.example.com":       false,
		"not a host":             false,
		strings.Repeat("a", 255): true,
		strings.Repeat("a", 256): false,
	} {
		if why := externalHost.Problem(host); (why == "") != ok {
			t.Errorf("Problem(%q) = %q, want it taken: %t", host, why, ok)
		}
	}
}

package kit_test

import (
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// A setting takes a plain host name or IP address, and every other shape only
// when it says so.
func TestHostName(t *testing.T) {
	t.Parallel()

	const shape = "is not a host name or IP address"

	plain := kit.HostName{MaxLength: 20}

	for host, want := range map[string]string{
		"nas":                     "",
		"NAS-1.example.com":       "",
		"192.0.2.7":               "",
		"2001:db8::1":             "",
		"2001:db8:0:0:0:0:0:0001": "",
		strings.Repeat("a", 20):   "",
		strings.Repeat("a", 21):   "is longer than 20 characters",
		"":                        shape,
		".":                       shape,
		"a..b":                    shape,
		"-a.example.com":          shape,
		"a-.example.com":          shape,
		"not a host":              shape,
	} {
		if got := plain.Problem(host); got != want {
			t.Errorf("Problem(%q) = %q, want %q", host, got, want)
		}
	}

	for host, h := range map[string]kit.HostName{
		"a_b.example.com": {MaxLength: 20, Underscore: true},
		"_nas_":           {MaxLength: 20, Underscore: true},
		"*.example.com":   {MaxLength: 20, Wildcard: true},
		"example.com.":    {MaxLength: 20, TrailingDot: true},
		"[2001:db8::1]":   {MaxLength: 20, Brackets: true},
	} {
		if got := h.Problem(host); got != "" {
			t.Errorf("%+v: Problem(%q) = %q, want none", h, host, got)
		}

		if got := plain.Problem(host); got != shape {
			t.Errorf("without the option, Problem(%q) = %q, want %q", host, got, shape)
		}
	}

	every := kit.HostName{MaxLength: 20, Underscore: true, Wildcard: true, TrailingDot: true, Brackets: true}
	for _, host := range []string{"", "*", "*.", ".", "a..", "*.*.a", "a.*.b", "[]", "[a]"} {
		if got := every.Problem(host); got != shape {
			t.Errorf("Problem(%q) = %q, want %q", host, got, shape)
		}
	}
}

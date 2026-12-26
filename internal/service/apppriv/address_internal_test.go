package apppriv

import "testing"

// The forms DSM 7.4.1 stores: it shortens and lower-cases IPv6, writes an
// IPv4-mapped address as IPv4, and keeps host bits and IPv4 masks as sent.
func TestCanonicalAddress(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ sent, want string }{
		{"192.0.2.1", "192.0.2.1"},
		{"192.0.2.5/255.255.255.0", "192.0.2.5/255.255.255.0"},
		{"192.0.2.1/255.255.255.255", "192.0.2.1/255.255.255.255"},
		{"192.0.2.5/24", "192.0.2.5/24"},
		{"192.0.2.0/0.0.0.0", "192.0.2.0/0.0.0.0"},
		{"2001:DB8::1", "2001:db8::1"},
		{"2001:db8:0:0:0:0:0:2", "2001:db8::2"},
		{"2001:DB8::/32", "2001:db8::/32"},
		{"2001:DB8:2:0:0:0:0:7/48", "2001:db8:2::7/48"},
		{"::ffff:192.0.2.1", "192.0.2.1"},
	} {
		if got, ok := canonicalAddress(tc.sent); !ok || got != tc.want {
			t.Errorf("%q: got %q, %v; want %q", tc.sent, got, ok, tc.want)
		}
	}

	for _, sent := range []string{
		"", "nas.example.com", "192.0.2.0/33", "192.0.2.0/024", "192.0.2.0/255.0.255.0", "192.0.2.0/2001:db8::",
		"2001:db8::/129", "2001:db8::/255.255.255.0", "fe80::1%eth0", "::ffff:192.0.2.0/120",
	} {
		if got, ok := canonicalAddress(sent); ok {
			t.Errorf("%q: got %q, want it refused", sent, got)
		}
	}
}

package appportal

import "testing"

// TestEndpointProblem: a source on the provider's endpoint is refused, the
// port the endpoint leaves out taken by its scheme, host names compared
// without case and addresses by value.
func TestEndpointProblem(t *testing.T) {
	t.Parallel()

	host := func(s string) *string { return &s }

	for _, c := range []struct {
		endpoint string
		host     *string
		port     int64
		refused  bool
	}{
		{"https://nas.example.com:5001", host("nas.example.com"), 5001, true},
		{"https://NAS.example.com:5001", host("nas.example.com"), 5001, true},
		{"https://nas.example.com:5001", nil, 5001, true},
		{"https://nas.example.com:5001", host("other.example.com"), 5001, false},
		{"https://nas.example.com:5001", host("nas.example.com"), 5000, false},
		{"https://nas.example.com", host("nas.example.com"), 443, true},
		{"https://nas.example.com/", host("nas.example.com"), 80, false},
		{"http://nas.example.com", host("nas.example.com"), 80, true},
		{"HTTP://nas.example.com", host("nas.example.com"), 80, true},
		{"https://[2001:db8::1]:8443", host("2001:db8:0:0:0:0:0:1"), 8443, true},
		{"https://[2001:db8::1]:8443", host("[2001:db8::1]"), 8443, true},
		{"https://192.0.2.7:8443", host("192.0.2.8"), 8443, false},
	} {
		if got := endpointProblem(c.endpoint, c.host, c.port) != ""; got != c.refused {
			h := "every host"
			if c.host != nil {
				h = *c.host
			}

			t.Errorf("endpoint %s, source %s:%d: refused %t, want %t", c.endpoint, h, c.port, got, c.refused)
		}
	}
}

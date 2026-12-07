package certificate

import (
	"testing"

	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
)

// A binding warns when the service it moves is the reverse proxy rule for
// the host the provider connects to.
func TestServesEndpoint(t *testing.T) {
	t.Parallel()

	rule := func(host string) dsmcertificate.Service {
		return dsmcertificate.Service{Subscriber: dsmcertificate.ReverseProxySubscriber, Service: "uuid", DisplayName: host}
	}

	for label, tc := range map[string]struct {
		endpoint string
		s        dsmcertificate.Service
		want     bool
	}{
		"the endpoint's host":       {"https://nas.example.com:5001", rule("nas.example.com"), true},
		"case and a trailing dot":   {"https://NAS.example.com.", rule("nas.example.com"), true},
		"another host":              {"https://nas.example.com:5001", rule("app.example.com"), false},
		"an address":                {"https://192.0.2.10:5001", rule("192.0.2.10"), true},
		"not a reverse proxy rule":  {"https://nas.example.com", dsmcertificate.Service{Subscriber: "smbftpd", Service: "ftpd", DisplayName: "nas.example.com"}, false},
		"an endpoint without host":  {"nas.example.com", rule("nas.example.com"), false},
		"an endpoint that is wrong": {"https://[::1", rule("::1"), false},
	} {
		if got := servesEndpoint(tc.endpoint, tc.s); got != tc.want {
			t.Errorf("%s: %v, want %v", label, got, tc.want)
		}
	}
}

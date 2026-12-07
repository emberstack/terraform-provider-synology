package provider_test

import (
	"crypto/tls"
	"net"
	"net/url"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// livePin dials the DSM the environment names, without verifying it, and
// returns the pin of the certificate it presents. Nothing is sent over the
// connection, and the pin is never stored.
func livePin(t *testing.T) string {
	t.Helper()

	u, err := url.Parse(os.Getenv(provider.EnvEndpoint))
	if err != nil || u.Host == "" {
		t.Fatalf("%s is not a URL with a host", provider.EnvEndpoint)
	}

	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}

	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 10 * time.Second},
		Config:    &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}, //nolint:gosec // Only reads the certificate to pin it.
	}

	conn, err := dialer.DialContext(t.Context(), "tcp", host)
	if err != nil {
		t.Fatalf("dialling DSM to read its certificate: %v", err)
	}
	defer func() { _ = conn.Close() }()

	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		t.Fatal("DSM presented no certificate")
	}

	return client.SPKIPin(certs[0])
}

// TestAccTLSPin shows that a pin the test DSM's certificate does not match
// stops the connection before anything is sent, then connects with the
// certificate pinned and verification otherwise off, and reads through a
// session. The matching step runs last, so the final destroy uses it. It
// changes nothing.
func TestAccTLSPin(t *testing.T) {
	acctest.PreCheck(t)

	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	pin := livePin(t)

	// The block wins over SYNOLOGY_INSECURE_SKIP_VERIFY, which a test DSM
	// with a self-signed certificate usually sets. SYNOLOGY_CA_FILE, when
	// set, still applies: then the CA, the hostname and the pin are checked.
	config := func(pin string) string {
		return `
provider "synology" {
  insecure_skip_verify = false
  tls_spki_sha256      = ["` + pin + `"]
}

data "synology_api_info" "auth" {
  names = ["SYNO.API.Auth"]
}

data "synology_groups" "all" {}
`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config:      config(randomPin(t)),
				ExpectError: regexp.MustCompile(`cannot\s+reach\s+DSM\s+\(tls-pin\)`),
			},
			{
				Config: config(pin),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_api_info.auth", "apis.SYNO.API.Auth.path", "entry.cgi"),
					resource.TestCheckResourceAttrSet("data.synology_groups.all", "groups.0.name"),
				),
			},
		},
	})
}

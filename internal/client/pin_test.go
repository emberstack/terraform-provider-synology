package client_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// writePEM writes der as a PEM certificate file and returns its path.
func writePEM(t *testing.T, der []byte) string {
	t.Helper()

	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	return file
}

// otherCA returns a self-signed CA certificate that signed nothing the fake
// serves.
func otherCA(t *testing.T) []byte {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "other CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	return der
}

// randomPin is a well-formed pin no certificate has.
func randomPin(t *testing.T) string {
	t.Helper()

	b := make([]byte, sha256.Size)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	return base64.StdEncoding.EncodeToString(b)
}

// localhostURL is the fake's endpoint under a name its certificate does not
// carry: the test certificate names 127.0.0.1 and example.com, not localhost.
func localhostURL(f *dsmfake.Fake) string {
	return strings.Replace(f.URL(), "127.0.0.1", "localhost", 1)
}

func transportCause(err error) string {
	var transportErr *client.TransportError
	if errors.As(err, &transportErr) {
		return transportErr.Cause
	}

	return ""
}

func TestSPKIPin(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	pin := client.SPKIPin(f.Server.Certificate())

	sum := sha256.Sum256(f.Server.Certificate().RawSubjectPublicKeyInfo)
	if pin != base64.StdEncoding.EncodeToString(sum[:]) || client.CheckSPKIPin(pin) != nil {
		t.Fatalf("SPKIPin = %q, want the base64 SHA-256 of the SubjectPublicKeyInfo", pin)
	}

	// The pin alone authenticates DSM: the CA (a self-signed certificate)
	// and the hostname are not checked, and a call that signs in works.
	for _, endpoint := range []string{f.URL(), localhostURL(f)} {
		c := newClient(t, client.Config{
			Endpoint:      endpoint,
			Username:      f.Username,
			Password:      client.NewSecret(f.Password),
			TLSSPKISHA256: []string{randomPin(t), pin},
		})

		if _, err := share.List(context.Background(), c); err != nil {
			t.Errorf("%s with a matching pin: %v", endpoint, err)
		}
	}
}

func TestSPKIPinMismatch(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c := newClient(t, client.Config{Endpoint: f.URL(), TLSSPKISHA256: []string{randomPin(t)}})

	_, err := c.APIInfo(context.Background(), nil)
	if transportCause(err) != "tls-pin" {
		t.Fatalf("error = %v, want a tls-pin TransportError", err)
	}

	if client.Transient(err) || client.OutcomeUnknown(err) {
		t.Errorf("a pin mismatch must be neither transient nor an unknown outcome: %v", err)
	}

	if !strings.Contains(err.Error(), "matches none of tls_spki_sha256") {
		t.Errorf("error %q does not explain the pin mismatch", err)
	}

	if f.Calls("SYNO.API.Info.query") != 0 {
		t.Errorf("a request reached DSM over a connection whose pin did not match")
	}
}

// TestSPKIPinWithCAFile: with ca_file as well, the chain, the hostname and the
// pin must all pass.
func TestSPKIPinWithCAFile(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	pin := client.SPKIPin(f.Server.Certificate())
	fakeCA := writePEM(t, f.Server.Certificate().Raw)

	cases := map[string]struct {
		endpoint, caFile, pin string
		cause                 string
	}{
		"all match":      {f.URL(), fakeCA, pin, ""},
		"pin mismatch":   {f.URL(), fakeCA, randomPin(t), "tls-pin"},
		"other CA":       {f.URL(), writePEM(t, otherCA(t)), pin, "x509-unknown-authority"},
		"other hostname": {localhostURL(f), fakeCA, pin, "x509-hostname"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := newClient(t, client.Config{Endpoint: tc.endpoint, CAFile: tc.caFile, TLSSPKISHA256: []string{tc.pin}})

			_, err := c.APIInfo(context.Background(), nil)
			if got := transportCause(err); got != tc.cause || (tc.cause == "" && err != nil) {
				t.Fatalf("error = %v, want cause %q", err, tc.cause)
			}
		})
	}
}

func TestSPKIPinConfig(t *testing.T) {
	t.Parallel()

	pin := randomPin(t)

	cases := map[string]struct {
		cfg  client.Config
		want string
	}{
		"with insecure_skip_verify": {client.Config{TLSSPKISHA256: []string{pin}, InsecureSkipVerify: true}, "mutually exclusive"},
		"not base64":                {client.Config{TLSSPKISHA256: []string{"not a pin!"}}, "not a base64 SHA-256 hash"},
		"wrong length":              {client.Config{TLSSPKISHA256: []string{base64.StdEncoding.EncodeToString([]byte("short"))}}, "not a base64 SHA-256 hash"},
		"empty entry":               {client.Config{TLSSPKISHA256: []string{pin, ""}}, "not a base64 SHA-256 hash"},
	}

	for name, tc := range cases {
		tc.cfg.Endpoint = "https://nas.example.com:5001"

		_, err := client.New(tc.cfg)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want it to mention %q", name, err, tc.want)
		}
	}

	if _, err := client.New(client.Config{Endpoint: "https://nas.example.com:5001", TLSSPKISHA256: []string{pin}}); err != nil {
		t.Errorf("a well-formed pin: %v", err)
	}
}

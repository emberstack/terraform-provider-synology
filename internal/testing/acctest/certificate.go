package acctest

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// Certificates are certificates DSM holds, named by their description. A
// sweep never deletes the default certificate; services still bound to a
// prefixed certificate (other than reverse proxy rules, which are swept
// first) are moved back to the default certificate before it is deleted.
var Certificates = Kind{
	Name: "certificate",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		certs, err := dsmcertificate.List(ctx, c)
		if err != nil {
			return nil, err
		}

		names := make([]string, 0, len(certs))
		for _, cert := range certs {
			names = append(names, cert.Description)
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		certs, err := dsmcertificate.List(ctx, c)
		if err != nil {
			return err
		}

		def, _ := dsmcertificate.Default(certs)

		for _, cert := range certs {
			if cert.Description != name || cert.IsDefault {
				continue
			}

			for _, s := range cert.Services {
				if _, err := dsmcertificate.SetService(ctx, c, s, cert.ID, def.ID); err != nil {
					return err
				}
			}

			if _, err := dsmcertificate.Delete(ctx, c, cert.ID); err != nil {
				return err
			}
		}

		return nil
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		certs, err := dsmcertificate.List(ctx, c)
		if err != nil {
			return false, err
		}

		for _, cert := range certs {
			if cert.Description == name && !cert.IsDefault {
				return true, nil
			}
		}

		return false, nil
	},
	Before: []Kind{ReverseProxyRules},
}

// DefaultCertificateClass is the write allow-list class that names, by its id,
// the one certificate RestoreDefaultCertificate may make the default: the
// certificate that was DSM's default before the tests. No other write admits
// it.
const DefaultCertificateClass = "default_certificate"

const (
	// defaultRestoreBudget bounds each wait of RestoreDefaultCertificate.
	defaultRestoreBudget = 2 * time.Minute
	// defaultRestoreGrace is how long it leaves DSM's web server to restart, when DSM
	// says it does, before reading again, as the certificate resources do.
	defaultRestoreGrace = 30 * time.Second
)

// methodRestoreDefault is the family's MethodSet with a write check of its own.
// The family's admits only certificates with the prefix, which the default
// certificate of a DSM does not have.
var methodRestoreDefault = func() client.Method {
	m := dsmcertificate.MethodSet
	m.Checks = []client.Check{{Param: "id", Is: client.IsAllowed, Class: DefaultCertificateClass}}

	return m
}()

// RestoreDefaultCertificate makes certificate id the default again, unless it
// is, and returns once DSM shows it. It changes nothing else of the
// certificate: it sends the description DSM lists.
func RestoreDefaultCertificate(ctx context.Context, c *client.Client, id string) error {
	restarts := false

	isDefault := func(ctx context.Context) (bool, error) {
		cert, found, err := dsmcertificate.Find(ctx, c, id)
		if err != nil {
			return false, err
		}

		if !found {
			return false, fmt.Errorf("DSM lists no certificate %s", id)
		}

		if cert.IsDefault {
			return true, nil
		}

		var raw json.RawMessage

		// Sent again while DSM does not show it: it asks for the same state.
		err = c.Call(ctx, methodRestoreDefault, client.Params{"id": cert.ID, "desc": cert.Description, "as_default": true}, &raw)
		if client.OutcomeUnknown(err) {
			return false, nil
		}

		var reply struct {
			RestartHTTPD bool `json:"restart_httpd"`
		}

		if json.Unmarshal(raw, &reply) == nil {
			restarts = restarts || reply.RestartHTTPD
		}

		return false, err
	}

	done, err := kit.Converge(ctx, defaultRestoreBudget, isDefault)
	if err == nil && done && restarts {
		time.Sleep(defaultRestoreGrace)

		done, err = kit.Converge(ctx, defaultRestoreBudget, isDefault)
	}

	switch {
	case err != nil:
		return fmt.Errorf("making certificate %s the default again: %w", id, err)
	case !done:
		return fmt.Errorf("DSM does not show certificate %s as the default again", id)
	}

	return nil
}

// SetupDefaultCertificate prepares a test that makes certificates of its own
// the default, after Setup. It skips the test unless the write allow-list names
// DSM's default certificate in DefaultCertificateClass, and makes that
// certificate the default again after the test, whatever its outcome, before
// Setup's sweep, which leaves a default certificate alone. The function it
// returns does the same within the test.
func SetupDefaultCertificate(t *testing.T, c *client.Client) (restore func()) {
	t.Helper()

	cfg, err := provider.ClientConfigFromEnv(os.LookupEnv, "acctest")
	if err != nil {
		t.Fatal(err)
	}

	certs, err := dsmcertificate.List(context.Background(), c)
	if err != nil {
		t.Fatalf("listing certificates: %v", err)
	}

	def, _ := dsmcertificate.Default(certs)
	leftover := strings.HasPrefix(def.Description, Prefix)

	allowed := cfg.WriteAllow[DefaultCertificateClass]
	if len(allowed) == 0 {
		if leftover {
			t.Skipf("%s names no %s, and the default certificate now, %s, is a test's own; name the one to make the default again",
				provider.EnvAccWriteAllow, DefaultCertificateClass, def.ID)
		}

		t.Skipf("%s does not list %s=%s, DSM's default certificate; changing the default is opt-in", provider.EnvAccWriteAllow, DefaultCertificateClass, def.ID)
	}

	original, found := dsmcertificate.ByID(certs, allowed[0])

	switch {
	case len(allowed) > 1:
		t.Fatalf("%s lists %d certificates in %s; list the default one alone", provider.EnvAccWriteAllow, len(allowed), DefaultCertificateClass)
	case !found:
		t.Fatalf("%s lists %s=%s, which DSM does not have", provider.EnvAccWriteAllow, DefaultCertificateClass, allowed[0])
	case strings.HasPrefix(original.Description, Prefix):
		t.Fatalf("certificate %s is a test's own; list the certificate that is DSM's default outside the tests", original.ID)
	case !original.IsDefault && !leftover:
		t.Fatalf("certificate %s is not DSM's default, %s is; list that one", original.ID, def.ID)
	}

	t.Cleanup(func() {
		if err := RestoreDefaultCertificate(context.Background(), c, original.ID); err != nil {
			t.Errorf("%v; make it the default by hand in Control Panel > Security > Certificate", err)
		}
	})

	restore = func() {
		t.Helper()

		if err := RestoreDefaultCertificate(context.Background(), c, original.ID); err != nil {
			t.Fatal(err)
		}
	}

	// A killed run left its own certificate the default.
	if leftover {
		restore()
	}

	return restore
}

// TestCertificate is a certificate made for one test, with its key, in PEM.
type TestCertificate struct {
	Key  []byte
	Cert []byte
	// Intermediate is the certificate that signed Cert, for a chain; nil
	// for a self-signed certificate.
	Intermediate []byte
	NotBefore    time.Time
	NotAfter     time.Time
}

// NewTestCertificate makes a self-signed RSA 2048 certificate for host and
// *.host, valid for 30 days from the start of the current second. Nothing
// is stored anywhere.
func NewTestCertificate(t testing.TB, host string) TestCertificate {
	t.Helper()

	return newCertificate(t, host, rsaKey(t), nil, nil, nil)
}

// NewTestCertificatePKCS1 is NewTestCertificate with its key in the PKCS#1 form
// (RSA PRIVATE KEY).
func NewTestCertificatePKCS1(t testing.TB, host string) TestCertificate {
	t.Helper()

	key := rsaKey(t)
	tc := newCertificate(t, host, key, nil, nil, nil)
	tc.Key = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	return tc
}

// NewTestCertificateECDSA is NewTestCertificate with an ECDSA P-256 key, in
// the SEC1 form OpenSSL writes (EC PRIVATE KEY).
func NewTestCertificateECDSA(t testing.TB, host string) TestCertificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	tc := newCertificate(t, host, key, nil, nil, nil)
	tc.Key = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})

	return tc
}

// NewTestCertificateNames is NewTestCertificate with IP addresses and e-mail
// addresses among its subject alternative names too.
func NewTestCertificateNames(t testing.TB, host string, ips []net.IP, emails []string) TestCertificate {
	t.Helper()

	return newCertificate(t, host, rsaKey(t), nil, nil, func(c *x509.Certificate) { c.IPAddresses, c.EmailAddresses = ips, emails })
}

// NewTestCertificateOrdered is NewTestCertificate whose subject alternative
// names are names alone, in that order: a net.IP is an IP address, a string
// with an @ an e-mail address, and any other string a DNS name.
func NewTestCertificateOrdered(t testing.TB, host string, names ...any) TestCertificate {
	t.Helper()

	var raw []asn1.RawValue

	for _, n := range names {
		switch v := n.(type) {
		case net.IP:
			ip := v.To4()
			if ip == nil {
				ip = v.To16()
			}

			raw = append(raw, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 7, Bytes: ip})
		case string:
			tag := 2
			if strings.Contains(v, "@") {
				tag = 1
			}

			raw = append(raw, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, Bytes: []byte(v)})
		default:
			t.Fatalf("NewTestCertificateOrdered: %T is not a name", n)
		}
	}

	san, err := asn1.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}

	return newCertificate(t, host, rsaKey(t), nil, nil, func(c *x509.Certificate) {
		c.DNSNames = nil
		c.ExtraExtensions = append(c.ExtraExtensions, pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: san})
	})
}

// NewTestChain makes a certificate for host and *.host signed by a test CA
// named "<host> CA", which it returns as the intermediate.
func NewTestChain(t testing.TB, host string) TestCertificate {
	t.Helper()

	caKey := rsaKey(t)
	start := time.Now().UTC().Truncate(time.Second)
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: host + " CA"},
		NotBefore:             start.Add(-time.Hour),
		NotAfter:              start.Add(60 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	if ca, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}

	tc := newCertificate(t, host, rsaKey(t), ca, caKey, nil)
	tc.Intermediate = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	return tc
}

func rsaKey(t testing.TB) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	return key
}

// newCertificate makes a certificate for host and *.host with key, signed by
// parent, or by itself when parent is nil; names changes it first, unless nil.
func newCertificate(t testing.TB, host string, key crypto.Signer, parent *x509.Certificate, parentKey crypto.Signer, names func(*x509.Certificate)) TestCertificate {
	t.Helper()

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 63))
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now().UTC().Truncate(time.Second)
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host},
		DNSNames:              []string{host, "*." + host},
		NotBefore:             start,
		NotAfter:              start.Add(30 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	if names != nil {
		names(template)
	}

	signer, signerKey := template, key
	if parent != nil {
		signer, signerKey = parent, parentKey
	}

	der, err := x509.CreateCertificate(rand.Reader, template, signer, key.Public(), signerKey)
	if err != nil {
		t.Fatal(err)
	}

	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	return TestCertificate{
		Key:       pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		Cert:      pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		NotBefore: start,
		NotAfter:  template.NotAfter,
	}
}

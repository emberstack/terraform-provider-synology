package acctest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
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

	return newCertificate(t, host, nil, nil, nil)
}

// NewTestCertificateNames is NewTestCertificate with IP addresses and e-mail
// addresses among its subject alternative names too.
func NewTestCertificateNames(t testing.TB, host string, ips []net.IP, emails []string) TestCertificate {
	t.Helper()

	return newCertificate(t, host, nil, nil, func(c *x509.Certificate) { c.IPAddresses, c.EmailAddresses = ips, emails })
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

	return newCertificate(t, host, nil, nil, func(c *x509.Certificate) {
		c.DNSNames = nil
		c.ExtraExtensions = append(c.ExtraExtensions, pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: san})
	})
}

// NewTestChain makes a certificate for host and *.host signed by a test CA
// named "<host> CA", which it returns as the intermediate.
func NewTestChain(t testing.TB, host string) TestCertificate {
	t.Helper()

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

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

	tc := newCertificate(t, host, ca, caKey, nil)
	tc.Intermediate = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	return tc
}

func newCertificate(t testing.TB, host string, parent *x509.Certificate, parentKey *rsa.PrivateKey, names func(*x509.Certificate)) TestCertificate {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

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

	der, err := x509.CreateCertificate(rand.Reader, template, signer, &key.PublicKey, signerKey)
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

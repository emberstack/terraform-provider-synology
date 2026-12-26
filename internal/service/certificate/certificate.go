// Package certificate holds the certificate resources and data sources:
// certificates DSM holds, which certificate serves each service, and reads of
// both.
package certificate

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"net"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a
// certificate write, its web server restart included.
const readBackBudget = 2 * time.Minute

const certKind = "certificate"

// leafCertificate is certificate_pem as the provider can compare it with
// DSM's certificate: DSM lists no fingerprint, serial or PEM.
type leafCertificate struct {
	CommonName       string
	SubjectAltNames  []string
	IssuerCommonName string
	NotBefore        time.Time
	NotAfter         time.Time
	cert             *x509.Certificate
}

// parseCertificate reads the first PEM certificate of text. DSM takes a chain
// after it.
func parseCertificate(text string) (leafCertificate, string) {
	block, _ := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE" {
		return leafCertificate{}, "is not a PEM certificate (-----BEGIN CERTIFICATE-----)"
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return leafCertificate{}, "cannot be parsed as an X.509 certificate"
	}

	return leafCertificate{
		CommonName:       cert.Subject.CommonName,
		SubjectAltNames:  listedNames(cert),
		IssuerCommonName: cert.Issuer.CommonName,
		NotBefore:        cert.NotBefore.UTC().Truncate(time.Second),
		NotAfter:         cert.NotAfter.UTC().Truncate(time.Second),
		cert:             cert,
	}, ""
}

// listed is l as DSM lists it, once imported as the certificate id described
// desc.
func (l leafCertificate) listed(id, desc string) dsmcertificate.Certificate {
	return dsmcertificate.Certificate{
		ID:              id,
		Description:     desc,
		Subject:         dsmcertificate.Name{CommonName: l.CommonName},
		SubjectAltNames: l.SubjectAltNames,
		Issuer:          dsmcertificate.Name{CommonName: l.IssuerCommonName},
		NotBefore:       l.NotBefore,
		NotAfter:        l.NotAfter,
	}
}

// oidSubjectAltName is the subject alternative name extension.
var oidSubjectAltName = asn1.ObjectIdentifier{2, 5, 29, 17}

// listedNames returns the subject alternative names DSM lists for cert, in
// the certificate's order: DNS names as they are and IP addresses in their
// canonical text. DSM leaves e-mail addresses out; how it lists a URI is not
// known, and a URI is left out too.
func listedNames(cert *x509.Certificate) []string {
	names := []string{}

	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(oidSubjectAltName) {
			continue
		}

		var seq asn1.RawValue
		if rest, err := asn1.Unmarshal(ext.Value, &seq); err != nil || len(rest) > 0 || !seq.IsCompound {
			break
		}

		for rest := seq.Bytes; len(rest) > 0; {
			var v asn1.RawValue

			var err error
			if rest, err = asn1.Unmarshal(rest, &v); err != nil {
				break
			}

			switch {
			case v.Class != asn1.ClassContextSpecific:
			case v.Tag == 2:
				names = append(names, string(v.Bytes))
			case v.Tag == 7 && (len(v.Bytes) == net.IPv4len || len(v.Bytes) == net.IPv6len):
				names = append(names, net.IP(v.Bytes).String())
			}
		}
	}

	return names
}

// checkIntermediates returns why text does not hold one or more PEM
// certificates, or "". DSM ignores other text around them, and refuses text
// without a certificate (5512).
func checkIntermediates(text string) string {
	rest := []byte(text)
	n := 0

	for {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}

		if block.Type != "CERTIFICATE" {
			return "holds a PEM block that is not a certificate"
		}

		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return "holds a certificate that cannot be parsed"
		}

		n++
		rest = next
	}

	if n == 0 {
		return "is not a list of PEM certificates"
	}

	return ""
}

// checkKey returns why key is not a PEM private key DSM takes for cert, or
// "". The reasons never quote the key.
func checkKey(key string, cert *x509.Certificate) string {
	block, _ := pem.Decode([]byte(key))
	if block == nil {
		return "private_key_wo is not a PEM private key"
	}

	var (
		parsedKey any
		err       error
	)

	switch block.Type {
	case "RSA PRIVATE KEY":
		parsedKey, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		parsedKey, err = x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		parsedKey, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "ENCRYPTED PRIVATE KEY":
		return "private_key_wo is encrypted; DSM needs it without a passphrase"
	default:
		return "private_key_wo is not a private key block; DSA keys are not supported"
	}

	if err != nil {
		return "private_key_wo cannot be parsed"
	}

	switch k := parsedKey.(type) {
	case *rsa.PrivateKey:
		if k.N.BitLen() <= 1024 {
			return "private_key_wo is an RSA key of 1024 bits or less, which DSM refuses as insecure"
		}
	case *ecdsa.PrivateKey, ed25519.PrivateKey:
	default:
		return "private_key_wo is a kind of key DSM does not support"
	}

	signer, ok := parsedKey.(crypto.Signer)
	if !ok || cert == nil {
		return ""
	}

	type equaler interface{ Equal(crypto.PublicKey) bool }

	if pub, ok := signer.Public().(equaler); ok && !pub.Equal(cert.PublicKey) {
		return "private_key_wo does not match certificate_pem"
	}

	return ""
}

// sameIdentity reports whether DSM's certificate shows what l holds.
func sameIdentity(c dsmcertificate.Certificate, l leafCertificate) bool {
	return c.Subject.CommonName == l.CommonName && c.Issuer.CommonName == l.IssuerCommonName &&
		c.NotBefore.Equal(l.NotBefore) && c.NotAfter.Equal(l.NotAfter) && sameNames(c.SubjectAltNames, l.SubjectAltNames)
}

// samePEM reports whether a and b are the same PEM: equal text, or the same
// blocks, so that other line endings are not new material.
func samePEM(a, b types.String) bool {
	if a.Equal(b) {
		return true
	}

	if !kit.Known(a) || !kit.Known(b) {
		return false
	}

	x, y := []byte(a.ValueString()), []byte(b.ValueString())

	for n := 0; ; n++ {
		var p, q *pem.Block

		p, x = pem.Decode(x)
		q, y = pem.Decode(y)

		if p == nil || q == nil {
			return n > 0 && p == nil && q == nil
		}

		if p.Type != q.Type || !bytes.Equal(p.Bytes, q.Bytes) {
			return false
		}
	}
}

func sameNames(a, b []string) bool {
	x, y := canonicalNames(a), canonicalNames(b)
	slices.Sort(x)
	slices.Sort(y)

	return slices.Equal(x, y)
}

// canonicalNames returns names with IP addresses in canonical text, so an
// address DSM writes another way still compares equal.
func canonicalNames(names []string) []string {
	out := make([]string, 0, len(names))

	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			n = ip.String()
		}

		out = append(out, n)
	}

	return out
}

func timeText(t time.Time) types.String {
	if t.IsZero() {
		return types.StringNull()
	}

	return types.StringValue(t.UTC().Format(time.RFC3339))
}

func stringList(values []string, diags *diag.Diagnostics) types.List {
	items := make([]attr.Value, 0, len(values))
	for _, v := range values {
		items = append(items, types.StringValue(v))
	}

	list, d := types.ListValue(types.StringType, items)
	diags.Append(d...)

	return list
}

// namesList is DSM's subject alternative names as state holds them: prior,
// when it holds the same names, so that DSM writing them in another order or
// form never reads as a change; DSM's list otherwise.
func namesList(prior types.List, listed []string, diags *diag.Diagnostics) types.List {
	if kit.Known(prior) {
		var names []string
		if d := prior.ElementsAs(context.Background(), &names, false); !d.HasError() && sameNames(names, listed) {
			return prior
		}
	}

	return stringList(listed, diags)
}

func servicesList(services []dsmcertificate.Service, diags *diag.Diagnostics) types.List {
	items := make([]attr.Value, 0, len(services))

	for _, s := range services {
		v, d := types.ObjectValue(serviceTypes, map[string]attr.Value{
			"subscriber":   types.StringValue(s.Subscriber),
			"service":      types.StringValue(s.Service),
			"display_name": types.StringValue(s.DisplayName),
		})
		diags.Append(d...)
		items = append(items, v)
	}

	list, d := types.ListValue(types.ObjectType{AttrTypes: serviceTypes}, items)
	diags.Append(d...)

	return list
}

// restartGrace is how long DSM's own certificate pages wait after a write
// that restarts the web server before they poll it again: the restart starts
// after the reply, so a read right away may still reach the server that is
// about to stop.
const restartGrace = 30 * time.Second

// waitRestart waits for DSM's web server to answer again after a write that
// restarts it, as DSM's UI does: restartGrace, then reads until one succeeds;
// reads that fail at the transport are retried within the read-back budget.
// A provider with a fixed read-back budget (tests set one) waits that budget
// instead of restartGrace.
func waitRestart(ctx context.Context, data *kit.ProviderData, r dsmcertificate.Result) error {
	if !r.RestartHTTPD {
		return nil
	}

	select {
	case <-ctx.Done():
		return kit.Problemf("stopped waiting for DSM's web server to restart: %s", ctx.Err())
	case <-time.After(data.Budget(restartGrace)):
	}

	_, err := kit.Converge(ctx, data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		_, err := dsmcertificate.List(ctx, data.Client)
		return err == nil, err
	})

	return err
}

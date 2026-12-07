// Package certificate holds the certificate resources and data sources:
// certificates DSM holds, which certificate serves each service, and reads of
// both.
package certificate

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"fmt"
	"net"
	"slices"
	"strings"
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

const (
	certKind    = "certificate"
	bindingKind = "certificate service binding"
)

// maxDescription is the longest description DSM's certificate editor takes.
const maxDescription = 64

var serviceTypes = map[string]attr.Type{"subscriber": types.StringType, "service": types.StringType, "display_name": types.StringType}

// parsed is what the provider can compare a certificate by: DSM lists no
// fingerprint, serial or PEM.
type parsed struct {
	CommonName       string
	SubjectAltNames  []string
	IssuerCommonName string
	NotBefore        time.Time
	NotAfter         time.Time
	cert             *x509.Certificate
}

// parseCertificate reads exactly one PEM certificate.
func parseCertificate(text string) (parsed, string) {
	block, rest := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE" {
		return parsed{}, "is not a PEM certificate (-----BEGIN CERTIFICATE-----)"
	}

	if next, _ := pem.Decode(rest); next != nil {
		return parsed{}, "holds more than one certificate; put the chain in intermediate_pem"
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return parsed{}, "cannot be parsed as an X.509 certificate"
	}

	return parsed{
		CommonName:       cert.Subject.CommonName,
		SubjectAltNames:  listedNames(cert),
		IssuerCommonName: cert.Issuer.CommonName,
		NotBefore:        cert.NotBefore.UTC().Truncate(time.Second),
		NotAfter:         cert.NotAfter.UTC().Truncate(time.Second),
		cert:             cert,
	}, ""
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

// checkIntermediates returns why text is not one or more PEM certificates, or
// "".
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

	if n == 0 || strings.TrimSpace(string(rest)) != "" {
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
		return "private_key_wo is a PEM block of type " + block.Type + ", not a private key; DSA keys are not supported"
	}

	if err != nil {
		return "private_key_wo cannot be parsed"
	}

	switch k := parsedKey.(type) {
	case *rsa.PrivateKey:
		if k.N.BitLen() <= 1024 {
			return "private_key_wo is an RSA key of 1024 bits or less, which DSM refuses as insecure"
		}
	case *ecdsa.PrivateKey:
	case ed25519.PrivateKey:
		return "private_key_wo is an Ed25519 key, which DSM does not support"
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

// sameIdentity reports whether DSM's certificate shows what p holds.
func sameIdentity(c dsmcertificate.Certificate, p parsed) bool {
	return c.Subject.CommonName == p.CommonName && c.Issuer.CommonName == p.IssuerCommonName &&
		c.NotBefore.Equal(p.NotBefore) && c.NotAfter.Equal(p.NotAfter) && sameNames(c.SubjectAltNames, p.SubjectAltNames)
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
	if known(prior) {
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

// servesDSMDetail explains why the provider will not change cert. A rename
// counts too: DSM's editor sends the default flag with every rename, and how
// DSM reads a rename without it is not verified.
func servesDSMDetail(c dsmcertificate.Certificate, what string) string {
	why := "is DSM's default certificate"
	if !c.IsDefault {
		why = "serves DSM's own web interface and Web API (system/default)"
	}

	return fmt.Sprintf("Certificate %q (id %s) %s. %s it could change the certificate DSM serves on its own HTTPS port, which the "+
		"provider connects to, so the provider writes nothing to it. Make another certificate the default in Control Panel > Security > "+
		"Certificate first.", c.Description, c.ID, why, what)
}

// guardsDSM reports whether changing c changes what DSM serves on its own
// HTTPS port.
func guardsDSM(c dsmcertificate.Certificate) bool {
	return c.IsDefault || c.ServesDSMWeb()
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

func known(v interface {
	IsNull() bool
	IsUnknown() bool
},
) bool {
	return !v.IsNull() && !v.IsUnknown()
}

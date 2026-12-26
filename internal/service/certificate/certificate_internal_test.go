package certificate

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
)

func pemText(blockType string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

// testLeaf is a self-signed certificate for host with key, in PEM. Every call
// with one host gives the same names and validity.
func testLeaf(t *testing.T, host string, key crypto.Signer) string {
	t.Helper()

	start := time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    start,
		NotAfter:     start.AddDate(1, 0, 0),
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}

	return pemText("CERTIFICATE", der)
}

func rsaKey(t *testing.T, bits int) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}

	return key
}

func ecKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	return key
}

func pkcs8(t *testing.T, key any) string {
	t.Helper()

	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	return pemText("PRIVATE KEY", der)
}

func sec1(t *testing.T, key *ecdsa.PrivateKey) string {
	t.Helper()

	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	return pemText("EC PRIVATE KEY", der)
}

// checkKey takes the RSA and ECDSA keys DSM does, in every PEM form, and says
// what is wrong with any other, without quoting it.
func TestCheckKey(t *testing.T) {
	t.Parallel()

	rsa2048, rsa1024, ec := rsaKey(t, 2048), rsaKey(t, 1024), ecKey(t)

	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	x25519, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	certFor := func(key crypto.Signer) *x509.Certificate {
		leaf, why := parseCertificate(testLeaf(t, "a.example.com", key))
		if why != "" {
			t.Fatal(why)
		}

		return leaf.cert
	}

	rsaCert, ecCert := certFor(rsa2048), certFor(ec)

	for label, tc := range map[string]struct {
		key  string
		cert *x509.Certificate
		want string
	}{
		"RSA in PKCS#8":               {pkcs8(t, rsa2048), rsaCert, ""},
		"RSA in PKCS#1":               {pemText("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsa2048)), rsaCert, ""},
		"ECDSA in PKCS#8":             {pkcs8(t, ec), ecCert, ""},
		"ECDSA in SEC1":               {sec1(t, ec), ecCert, ""},
		"certificate not known yet":   {pkcs8(t, rsa2048), nil, ""},
		"another certificate's":       {pkcs8(t, rsaKey(t, 2048)), rsaCert, "private_key_wo does not match certificate_pem"},
		"of another kind":             {pkcs8(t, ec), rsaCert, "private_key_wo does not match certificate_pem"},
		"not PEM":                     {"secret-text", rsaCert, "private_key_wo is not a PEM private key"},
		"another block":               {pemText("SECRET LABEL", []byte("x")), rsaCert, "private_key_wo is not a private key block; DSA keys are not supported"},
		"not a key inside":            {pemText("PRIVATE KEY", []byte("x")), rsaCert, "private_key_wo cannot be parsed"},
		"encrypted":                   {pemText("ENCRYPTED PRIVATE KEY", []byte("x")), rsaCert, "private_key_wo is encrypted; DSM needs it without a passphrase"},
		"RSA of 1024 bits":            {pkcs8(t, rsa1024), certFor(rsa1024), "private_key_wo is an RSA key of 1024 bits or less, which DSM refuses as insecure"},
		"Ed25519":                     {pkcs8(t, ed), certFor(ed), ""},
		"X25519, which cannot sign":   {pkcs8(t, x25519), rsaCert, "private_key_wo is a kind of key DSM does not support"},
		"RSA of 1024 bits, no cert":   {pkcs8(t, rsa1024), nil, "private_key_wo is an RSA key of 1024 bits or less, which DSM refuses as insecure"},
		"a certificate, not its key":  {testLeaf(t, "a.example.com", rsa2048), rsaCert, "private_key_wo is not a private key block; DSA keys are not supported"},
		"text before the block is ok": {"Bag Attributes\n" + pkcs8(t, rsa2048), rsaCert, ""},
	} {
		if got := checkKey(tc.key, tc.cert); got != tc.want {
			t.Errorf("%s: %q, want %q", label, got, tc.want)
		}
	}
}

func TestParseCertificate(t *testing.T) {
	t.Parallel()

	key := ecKey(t)
	a, b := testLeaf(t, "a.example.com", key), testLeaf(t, "b.example.com", key)

	leaf, why := parseCertificate(a)
	if why != "" || leaf.CommonName != "a.example.com" || leaf.IssuerCommonName != "a.example.com" ||
		!leaf.NotBefore.Equal(time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)) || leaf.cert == nil {
		t.Errorf("parsed %+v, %q", leaf, why)
	}

	for label, tc := range map[string]struct{ text, want string }{
		"text after it":          {a + "trailing text\n", ""},
		"empty":                  {"", "is not a PEM certificate (-----BEGIN CERTIFICATE-----)"},
		"not PEM":                {"text", "is not a PEM certificate (-----BEGIN CERTIFICATE-----)"},
		"a key":                  {sec1(t, key), "is not a PEM certificate (-----BEGIN CERTIFICATE-----)"},
		"two":                    {a + b, ""},
		"not X.509 in the block": {pemText("CERTIFICATE", []byte("x")), "cannot be parsed as an X.509 certificate"},
	} {
		if _, got := parseCertificate(tc.text); got != tc.want {
			t.Errorf("%s: %q, want %q", label, got, tc.want)
		}
	}
}

func TestCheckIntermediates(t *testing.T) {
	t.Parallel()

	key := ecKey(t)
	a, b := testLeaf(t, "a.example.com", key), testLeaf(t, "b.example.com", key)

	for label, tc := range map[string]struct{ text, want string }{
		"one":                    {a, ""},
		"two, with a comment":    {a + "# the root\n" + b + "\n", ""},
		"empty":                  {"", "is not a list of PEM certificates"},
		"not PEM":                {"text", "is not a list of PEM certificates"},
		"text after the last":    {a + "trailing text\n", ""},
		"a key among them":       {a + sec1(t, key), "holds a PEM block that is not a certificate"},
		"not X.509 in the block": {a + pemText("CERTIFICATE", []byte("x")), "holds a certificate that cannot be parsed"},
	} {
		if got := checkIntermediates(tc.text); got != tc.want {
			t.Errorf("%s: %q, want %q", label, got, tc.want)
		}
	}
}

// needsImport decides whether an update sends the private key again: for other
// material or another key version, and for a certificate DSM shows differently,
// but not for other line endings, nor for a certificate an import brought into
// state that DSM shows as configured.
func TestNeedsImport(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	key := ecKey(t)
	a, b := testLeaf(t, "a.example.com", key), testLeaf(t, "b.example.com", key)
	// The names and validity of a, another certificate.
	renewed := testLeaf(t, "a.example.com", ecKey(t))
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

	// model is a certificate DSM shows as shown, with leaf and
	// intermediate as its PEMs.
	model := func(shown string, leaf, intermediate types.String, version int64) certificateModel {
		m := certificateModel{CertificatePEM: types.StringValue(shown), IntermediatePEM: intermediate, PrivateKeyWOVersion: types.Int64Value(version)}
		plannedIdentity(&m, &diags)
		m.CertificatePEM = leaf

		return m
	}

	text, none := types.StringValue, types.StringNull()
	state := model(a, text(a), text(b), 1)

	for label, tc := range map[string]struct {
		plan, state certificateModel
		want        bool
	}{
		"nothing new":                          {state, state, false},
		"other line endings":                   {model(a, text(crlf(a)), text(crlf(b)), 1), state, false},
		"another certificate":                  {model(b, text(b), text(b), 1), state, true},
		"another one of the same names":        {model(a, text(renewed), text(b), 1), state, true},
		"a certificate not known yet":          {model(a, types.StringUnknown(), text(b), 1), state, true},
		"other intermediates":                  {model(a, text(a), text(b+a), 1), state, true},
		"no intermediates any more":            {model(a, text(a), none, 1), state, true},
		"intermediates not known yet":          {model(a, text(a), types.StringUnknown(), 1), state, true},
		"another key version":                  {model(a, text(a), text(b), 2), state, true},
		"after terraform import":               {model(a, text(a), text(b), 2), model(a, none, none, 0), false},
		"after terraform import, another cert": {model(a, text(a), text(b), 1), model(b, none, none, 0), true},
	} {
		if got := needsImport(tc.plan, tc.state); got != tc.want {
			t.Errorf("%s: %v, want %v", label, got, tc.want)
		}
	}

	if diags.HasError() {
		t.Fatal(diags)
	}
}

// madeSince tells the certificate an import made from one DSM listed before,
// also one with the same description and names, and gives up when several
// could be it.
func TestMadeSince(t *testing.T) {
	t.Parallel()

	want, why := parseCertificate(testLeaf(t, "a.example.com", ecKey(t)))
	if why != "" {
		t.Fatal(why)
	}

	other := want.listed("Crt009", "tfacc-cert")
	other.Subject.CommonName = "b.example.com"

	old, first, second := want.listed("Crt001", "tfacc-cert"), want.listed("Crt002", "tfacc-cert"), want.listed("Crt003", "tfacc-cert")
	before := []dsmcertificate.Certificate{old}

	for label, tc := range map[string]struct {
		after []dsmcertificate.Certificate
		want  string
	}{
		"nothing new":         {[]dsmcertificate.Certificate{old}, ""},
		"one new":             {[]dsmcertificate.Certificate{old, first}, "Crt002"},
		"two new":             {[]dsmcertificate.Certificate{old, first, second}, ""},
		"another certificate": {[]dsmcertificate.Certificate{old, other}, ""},
		"another description": {[]dsmcertificate.Certificate{old, want.listed("Crt004", "tfacc-other")}, ""},
	} {
		if got, found := madeSince(before, tc.after, "tfacc-cert", want); got != tc.want || found != (tc.want != "") {
			t.Errorf("%s: %q, %v, want %q", label, got, found, tc.want)
		}
	}
}

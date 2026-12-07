package certificate_test

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func find(t *testing.T, c *client.Client, id string) certificate.Certificate {
	t.Helper()

	cert, found, err := certificate.Find(context.Background(), c, id)
	if err != nil || !found {
		t.Fatalf("certificate %s: found %v, %v", id, found, err)
	}

	return cert
}

// contract is how the certificate APIs answer the calls the provider makes,
// including the refusals it relies on. It binds only a reverse proxy rule of
// its own, and never touches the default certificate's material.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	host := dsmtest.Prefix + token + ".example.com"
	a := acctest.NewTestCertificate(t, host)
	b := acctest.NewTestCertificate(t, "b-"+host)
	desc := dsmtest.Prefix + token + "-a"

	created, err := certificate.Import(ctx, c, "", desc, certificate.Material{Key: a.Key, Certificate: a.Cert})
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	if created.ID == "" || created.RestartHTTPD {
		t.Errorf("import answered %+v; want an id, and no web server restart for a certificate nothing uses", created)
	}

	got := find(t, c, created.ID)
	if got.Description != desc || got.IsDefault || got.Subject.CommonName != host || len(got.SubjectAltNames) != 2 ||
		got.Issuer.CommonName != host || len(got.Services) != 0 || !got.NotAfter.Equal(a.NotAfter) || !got.NotBefore.Equal(a.NotBefore) {
		t.Errorf("listed certificate = %+v", got)
	}

	// DSM does not keep descriptions unique: the provider has to.
	dup, err := certificate.Import(ctx, c, "", desc, certificate.Material{Key: b.Key, Certificate: b.Cert})
	if err != nil || dup.ID == "" || dup.ID == created.ID {
		t.Fatalf("a second import with the same description answered %+v, %v; want a new certificate", dup, err)
	}

	if _, err := certificate.List(ctx, c); err != nil {
		t.Fatalf("list: %v", err)
	}

	if _, err := certificate.Delete(ctx, c, dup.ID); err != nil {
		t.Errorf("delete: %v", err)
	}

	// A chain: the intermediate travels as inter_cert, and the issuer is
	// the intermediate's subject.
	chain := acctest.NewTestChain(t, "c-"+host)

	chained, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-c", certificate.Material{Key: chain.Key, Certificate: chain.Cert, Intermediate: chain.Intermediate})
	if err != nil {
		t.Fatalf("import with an intermediate: %v", err)
	}

	if got := find(t, c, chained.ID); got.Issuer.CommonName != "c-"+host+" CA" || got.Subject.CommonName != "c-"+host {
		t.Errorf("chained certificate = subject %q, issuer %q", got.Subject.CommonName, got.Issuer.CommonName)
	}

	if _, err := certificate.Delete(ctx, c, chained.ID); err != nil {
		t.Errorf("delete: %v", err)
	}

	// DSM lists a certificate's DNS names and IP addresses in the
	// certificate's own order, and leaves e-mail addresses out.
	ordered := acctest.NewTestCertificateOrdered(t, "o-"+host, net.ParseIP("192.0.2.10"), "o-"+host, "tfacc@example.com", net.ParseIP("2001:db8::1"), "*.o-"+host)

	o, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-o", certificate.Material{Key: ordered.Key, Certificate: ordered.Cert})
	if err != nil {
		t.Fatalf("import with IP and e-mail names: %v", err)
	}

	if got, want := find(t, c, o.ID).SubjectAltNames, []string{"192.0.2.10", "o-" + host, "2001:db8::1", "*.o-" + host}; !slices.Equal(got, want) {
		t.Errorf("listed names = %q, want %q", got, want)
	}

	if _, err := certificate.Delete(ctx, c, o.ID); err != nil {
		t.Errorf("delete: %v", err)
	}

	// A key that does not match the certificate is refused.
	if _, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-x", certificate.Material{Key: b.Key, Certificate: a.Cert}); client.ErrorCode(err) != certificate.CodeKeyMismatch {
		t.Errorf("import with a mismatched key answered %v, want code %d", err, certificate.CodeKeyMismatch)
	}

	// An import with an id replaces that certificate's material in place.
	replaced, err := certificate.Import(ctx, c, created.ID, desc, certificate.Material{Key: b.Key, Certificate: b.Cert})
	if err != nil {
		t.Fatalf("replace: %v", err)
	}

	if replaced.ID != created.ID {
		t.Errorf("replace answered id %q, want %q", replaced.ID, created.ID)
	}

	if got := find(t, c, created.ID); got.Subject.CommonName != "b-"+host {
		t.Errorf("after replace, common name = %s", got.Subject.CommonName)
	}

	renamed := dsmtest.Prefix + token + "-b"
	if _, err := certificate.SetDescription(ctx, c, created.ID, renamed); err != nil {
		t.Fatalf("set: %v", err)
	}

	if got := find(t, c, created.ID); got.Description != renamed || got.IsDefault {
		t.Errorf("after set, certificate = %+v", got)
	}

	// A reverse proxy rule is a service of the default certificate, which
	// moves to ours and back.
	rule := appportal.Rule{
		Description: dsmtest.Prefix + token + "-r",
		Source:      appportal.Endpoint{Protocol: appportal.ProtocolHTTPS, Host: &host, Port: 443},
		Destination: appportal.Endpoint{Protocol: appportal.ProtocolHTTP, Host: ptr("localhost"), Port: 5000},
		Headers:     []appportal.Header{}, ConnectTimeout: 60, ReadTimeout: 60, SendTimeout: 60, HTTPVersion: appportal.HTTPVersion11,
	}

	if err := appportal.CreateRule(ctx, c, rule); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	rules, err := appportal.Rules(ctx, c)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}

	var uuid string

	for _, r := range rules {
		if r.SameSource(&host, 443) {
			uuid = r.UUID
		}
	}

	certs, err := certificate.List(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	svc, under, ok := certificate.FindService(certs, certificate.ReverseProxySubscriber, uuid)
	if !ok || !under.IsDefault || svc.DisplayName != host {
		t.Fatalf("the rule's service = %+v under %s (default %v), found %v", svc, under.ID, under.IsDefault, ok)
	}

	if r, err := certificate.SetService(ctx, c, svc, under.ID, created.ID); err != nil || r.RestartHTTPD {
		t.Fatalf("bind answered %+v, %v; want no web server restart", r, err)
	}

	waitBound(t, c, uuid, created.ID)

	// DSM's own web service is never moved.
	if web, _, ok := certificate.FindService(certs, certificate.DSMWebSubscriber, certificate.DSMWebService); ok {
		if _, err := certificate.SetService(ctx, c, web, under.ID, created.ID); err == nil {
			t.Errorf("SetService moved DSM's own web service")
		}
	}

	// A certificate that serves a service is still deleted; the service goes
	// back to the default certificate.
	if _, err := certificate.Delete(ctx, c, created.ID); err != nil {
		t.Fatalf("delete of a bound certificate: %v", err)
	}

	if _, found, err := certificate.Find(ctx, c, created.ID); err != nil || found {
		t.Errorf("after delete, found %v, %v", found, err)
	}

	waitBound(t, c, uuid, under.ID)

	if err := appportal.DeleteRule(ctx, c, uuid); err != nil {
		t.Errorf("delete rule: %v", err)
	}
}

// waitBound reads until the rule's service is listed under certificate id;
// DSM may restart its web server meanwhile.
func waitBound(t *testing.T, c *client.Client, uuid, id string) {
	t.Helper()

	var last string

	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		certs, err := certificate.List(context.Background(), c)
		if err != nil {
			continue
		}

		if _, under, ok := certificate.FindService(certs, certificate.ReverseProxySubscriber, uuid); ok {
			last = under.ID
			if under.ID == id {
				return
			}
		}
	}

	t.Fatalf("the rule's service is under %q, want %q", last, id)
}

func ptr[T any](v T) *T { return &v }

func TestCertificateContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Certificate")
}

func TestAccCertificateContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Certificates)

	contract(t, c, token)
}

func TestParseValidity(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"Dec  5 15:18:48 2026 GMT": "2026-12-05T15:18:48Z",
		"Dec 15 15:18:48 2026 GMT": "2026-12-15T15:18:48Z",
	} {
		if got := certificate.ParseValidity(text).Format(time.RFC3339); got != want {
			t.Errorf("ParseValidity(%q) = %s, want %s", text, got, want)
		}
	}

	if !certificate.ParseValidity("not a date").IsZero() {
		t.Error("ParseValidity of garbage is not zero")
	}
}

package certificate_test

import (
	"context"
	"maps"
	"net"
	"slices"
	"strings"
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

	created, err := certificate.Import(ctx, c, "", desc, false, certificate.Material{Key: a.Key, Certificate: a.Cert})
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

	// DSM does not keep descriptions unique, on an import or on a rename.
	dup, err := certificate.Import(ctx, c, "", desc, false, certificate.Material{Key: b.Key, Certificate: b.Cert})
	if err != nil || dup.ID == "" || dup.ID == created.ID {
		t.Fatalf("a second import with the same description answered %+v, %v; want a new certificate", dup, err)
	}

	if got := find(t, c, dup.ID); got.Description != desc || got.Subject.CommonName != "b-"+host {
		t.Errorf("the second certificate of the description = %+v", got)
	}

	for _, d := range []string{dsmtest.Prefix + token + "-d", desc} {
		if _, err := certificate.SetDescription(ctx, c, dup.ID, d, false); err != nil {
			t.Fatalf("set the description to %q: %v", d, err)
		}

		if got := find(t, c, dup.ID); got.Description != d {
			t.Errorf("after set, description = %q, want %q", got.Description, d)
		}
	}

	if got := find(t, c, created.ID); got.Description != desc || got.Subject.CommonName != host {
		t.Errorf("the first certificate of the description = %+v", got)
	}

	if _, err := certificate.Delete(ctx, c, dup.ID); err != nil {
		t.Errorf("delete: %v", err)
	}

	// A chain: the intermediate travels as inter_cert, and the issuer is
	// the intermediate's subject.
	chain := acctest.NewTestChain(t, "c-"+host)

	chained, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-c", false, certificate.Material{Key: chain.Key, Certificate: chain.Cert, Intermediate: chain.Intermediate})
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

	o, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-o", false, certificate.Material{Key: ordered.Key, Certificate: ordered.Cert})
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
	if _, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-x", false, certificate.Material{Key: b.Key, Certificate: a.Cert}); client.ErrorCode(err) != certificate.CodeKeyMismatch {
		t.Errorf("import with a mismatched key answered %v, want code %d", err, certificate.CodeKeyMismatch)
	}

	// So is an intermediate that did not sign the certificate.
	if _, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-x", false,
		certificate.Material{Key: a.Key, Certificate: a.Cert, Intermediate: chain.Intermediate}); client.ErrorCode(err) != certificate.CodeChainUnverifiable {
		t.Errorf("import with a foreign intermediate answered %v, want code %d", err, certificate.CodeChainUnverifiable)
	}

	// An import with an id replaces that certificate's material in place.
	replaced, err := certificate.Import(ctx, c, created.ID, desc, false, certificate.Material{Key: b.Key, Certificate: b.Cert})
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
	if _, err := certificate.SetDescription(ctx, c, created.ID, renamed, false); err != nil {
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

// defaultContract is how DSM makes another certificate its default, and the
// original one again: a set of the description with as_default, which moves no
// service. The certificate that is the default when it starts must be the one
// the client's write allow-list names.
func defaultContract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()

	certs, err := certificate.List(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	original, ok := certificate.Default(certs)
	if !ok {
		t.Fatal("DSM lists no default certificate")
	}

	services := servicesOf(certs)
	tc := acctest.NewTestCertificate(t, dsmtest.Prefix+token+"-def.example.com")

	created, err := certificate.Import(ctx, c, "", dsmtest.Prefix+token+"-def", false, certificate.Material{Key: tc.Key, Certificate: tc.Cert})
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	r, err := certificate.MakeDefault(ctx, c, find(t, c, created.ID))
	if err != nil {
		t.Fatalf("make another certificate the default: %v", err)
	}

	t.Logf("making another certificate the default answered restart_httpd %v", r.RestartHTTPD)
	waitDefault(t, c, r, created.ID, services)

	renamed := dsmtest.Prefix + token + "-def-2"

	r, err = certificate.SetDescription(ctx, c, created.ID, renamed, true)
	if err != nil {
		t.Fatalf("rename the default certificate: %v", err)
	}

	if got := waitDefault(t, c, r, created.ID, services); got.Description != renamed {
		t.Errorf("after set, description = %q, want %q", got.Description, renamed)
	}

	if err := acctest.RestoreDefaultCertificate(ctx, c, original.ID); err != nil {
		t.Fatal(err)
	}

	if got := waitDefault(t, c, certificate.Result{}, original.ID, services); got.Description != original.Description {
		t.Errorf("the original default is described %q, was %q", got.Description, original.Description)
	}

	if _, err := certificate.Delete(ctx, c, created.ID); err != nil {
		t.Errorf("delete: %v", err)
	}
}

// servicesOf maps every service to the id of the certificate it is on.
func servicesOf(certs []certificate.Certificate) map[string]string {
	on := map[string]string{}

	for _, cert := range certs {
		for _, s := range cert.Services {
			on[s.Key()] = cert.ID
		}
	}

	return on
}

// waitDefault waits out the restart r announces, then reads until certificate
// id is the default, and checks that it is the only one and that services are
// where they were. It returns the certificate.
func waitDefault(t *testing.T, c *client.Client, r certificate.Result, id string, services map[string]string) certificate.Certificate {
	t.Helper()

	if r.RestartHTTPD {
		time.Sleep(30 * time.Second)
	}

	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		certs, err := certificate.List(context.Background(), c)
		if err != nil {
			continue
		}

		cert, found := certificate.ByID(certs, id)
		if !found || !cert.IsDefault {
			continue
		}

		for _, other := range certs {
			if other.IsDefault && other.ID != id {
				t.Errorf("certificates %s and %s are both the default", id, other.ID)
			}
		}

		if got := servicesOf(certs); !maps.Equal(got, services) {
			t.Errorf("services are on %v, were on %v", got, services)
		}

		return cert
	}

	t.Fatalf("certificate %s did not become the default", id)

	return certificate.Certificate{}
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

// allowingClient is dsmtest.FakeClient with ids in the write allow-list as
// default certificates. It returns the directory of the recordings too.
func allowingClient(t *testing.T, f *dsmfake.Fake, ids ...string) (*client.Client, string) {
	t.Helper()

	dir := t.TempDir()

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		ShapeDir:           dir,
		WritePrefix:        dsmtest.Prefix,
		WriteAllow:         map[string][]string{acctest.DefaultCertificateClass: ids},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c, dir
}

func TestCertificateDefaultContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	c, recordings := allowingClient(t, f, dsmfake.DefaultCertificateID)

	defaultContract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	// No API names: this contract sends only some of the certificate calls.
	dsmtest.CheckShapes(t, recordings)
}

func TestAccCertificateDefaultContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Certificates)
	acctest.SetupDefaultCertificate(t, c)

	defaultContract(t, c, token)
}

// The allow-list class admits one write to one certificate: making it the
// default again. Every other write to it stays refused, and so is that write to
// any other certificate, or without the class.
func TestDefaultCertificateWriteGuard(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := dsmfake.New(t)
	original := dsmfake.DefaultCertificateID

	unlisted, _ := dsmtest.FakeClient(t, f)
	listed, _ := allowingClient(t, f, original)

	var ids []string

	for _, host := range []string{"tfacc-a.example.com", "tfacc-b.example.com"} {
		tc := acctest.NewTestCertificate(t, host)

		r, err := certificate.Import(ctx, unlisted, "", host, false, certificate.Material{Key: tc.Key, Certificate: tc.Cert})
		if err != nil {
			t.Fatal(err)
		}

		ids = append(ids, r.ID)
	}

	if _, err := certificate.MakeDefault(ctx, unlisted, find(t, unlisted, ids[0])); err != nil {
		t.Fatalf("make a tfacc- certificate the default: %v", err)
	}

	def := find(t, listed, original)
	tc := acctest.NewTestCertificate(t, "tfacc-c.example.com")

	for what, write := range map[string]func() error{
		"restore without the class":           func() error { return acctest.RestoreDefaultCertificate(ctx, unlisted, original) },
		"restore of a certificate not listed": func() error { return acctest.RestoreDefaultCertificate(ctx, listed, ids[1]) },
		"the provider's own make-default":     func() error { _, err := certificate.MakeDefault(ctx, listed, def); return err },
		"rename": func() error {
			_, err := certificate.SetDescription(ctx, listed, original, "tfacc-x", false)
			return err
		},
		"import": func() error {
			_, err := certificate.Import(ctx, listed, original, "tfacc-x", false, certificate.Material{Key: tc.Key, Certificate: tc.Cert})
			return err
		},
		"delete": func() error { _, err := certificate.Delete(ctx, listed, original); return err },
	} {
		if err := write(); err == nil || !strings.Contains(err.Error(), "write guard") {
			t.Errorf("%s: %v, want the write guard's refusal", what, err)
		}
	}

	if got := f.CurrentDefaultCertificate(); got != ids[0] {
		t.Fatalf("the default is %s, want %s", got, ids[0])
	}

	if err := acctest.RestoreDefaultCertificate(ctx, listed, original); err != nil {
		t.Fatal(err)
	}

	if got := f.CurrentDefaultCertificate(); got != original {
		t.Errorf("the default is %s, want %s", got, original)
	}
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

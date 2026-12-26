package client_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// quietServer starts a TLS server that keeps failed handshakes out of the test
// output.
func quietServer(t *testing.T, h http.HandlerFunc, configure func(*httptest.Server)) *httptest.Server {
	t.Helper()

	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)

	if configure != nil {
		configure(srv)
	}

	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv
}

// expiredCertificate is a self-signed certificate for 127.0.0.1 whose validity
// ended.
func expiredCertificate(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "dsm.test"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:             time.Now().Add(-2 * time.Hour),
		NotAfter:              time.Now().Add(-time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, der
}

// Each cause of a failed connection names the remedy that fits it, and none
// that does not.
func TestTransportCauses(t *testing.T) {
	t.Parallel()

	ok := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"success":true,"data":{}}`)) }

	tlsServer := quietServer(t, ok, nil)

	cert, der := expiredCertificate(t)
	expired := quietServer(t, ok, func(s *httptest.Server) { s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}} })

	plain := httptest.NewServer(http.HandlerFunc(ok))
	t.Cleanup(plain.Close)

	closed := httptest.NewTLSServer(http.HandlerFunc(ok))
	closed.Close()

	cut := quietServer(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		panic(http.ErrAbortHandler)
	}, nil)

	short := quietServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte(`{"success"`))
	}, nil)

	for name, tc := range map[string]struct {
		cfg    client.Config
		cause  client.TransportCause
		says   string
		hasNot string
	}{
		"unknown authority": {client.Config{Endpoint: tlsServer.URL}, client.CauseUnknownAuthority, "ca_file", ""},
		"host name": {client.Config{Endpoint: strings.Replace(tlsServer.URL, "127.0.0.1", "localhost", 1), CAFile: writePEM(t, tlsServer.Certificate().Raw)},
			client.CauseHostname, "tls_spki_sha256", "ca_file"},
		"expired":        {client.Config{Endpoint: expired.URL, CAFile: writePEM(t, der)}, client.CauseCertificate, "expired", "ca_file"},
		"plain HTTP":     {client.Config{Endpoint: strings.Replace(plain.URL, "http://", "https://", 1)}, client.CauseNotTLS, "does not serve HTTPS", ""},
		"closed port":    {client.Config{Endpoint: closed.URL}, client.CauseConnect, "check endpoint", ""},
		"cut connection": {client.Config{Endpoint: cut.URL, InsecureSkipVerify: true}, client.CauseEOF, "", ""},
		"cut reply":      {client.Config{Endpoint: short.URL, InsecureSkipVerify: true}, client.CauseEOF, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := newClient(t, tc.cfg).APIInfo(context.Background(), nil)
			if got := transportCause(err); got != tc.cause {
				t.Fatalf("error = %v, want cause %q", err, tc.cause)
			}

			if !strings.Contains(err.Error(), tc.says) || (tc.hasNot != "" && strings.Contains(err.Error(), tc.hasNot)) {
				t.Errorf("error %q, want it to mention %q and not %q", err, tc.says, tc.hasNot)
			}
		})
	}
}

// Plain HTTP to a port that serves HTTPS is the web server's refusal, not a
// crashed handler.
func TestPlainHTTPToAnHTTPSPort(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Server.Config.ErrorLog = log.New(io.Discard, "", 0)
	c := newClient(t, client.Config{Endpoint: strings.Replace(f.URL(), "https://", "http://", 1)})

	_, err := c.APIInfo(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "start endpoint with https://") {
		t.Fatalf("error = %v, want it to suggest https://", err)
	}

	if !client.IsSafe(err) || client.Transient(err) {
		t.Errorf("want a safe, permanent error: %v", err)
	}
}

func TestUnreadableCAFile(t *testing.T) {
	t.Parallel()

	_, err := client.New(client.Config{Endpoint: "https://nas.example.com", CAFile: filepath.Join(t.TempDir(), "missing.pem")})
	if err == nil || !strings.Contains(err.Error(), "ca_file") {
		t.Fatalf("error = %v, want it to name ca_file", err)
	}
}

// Whether DSM may have acted on a write follows from what went over the wire: a
// request that was written and lost its reply may have been carried out, one
// whose connection failed was not.
func TestOutcomeOfALostWrite(t *testing.T) {
	t.Parallel()

	t.Run("reply lost", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		c := fakeClient(t, f)

		f.LoseReplyOnce("SYNO.Core.Group.create")

		err := c.Call(context.Background(), groupCreate, client.Params{"name": "tfacc-g", "description": ""}, nil)
		if transportCause(err) == "" || !client.OutcomeUnknown(err) {
			t.Fatalf("error = %v, want a transport failure with an unknown outcome", err)
		}

		if n := f.Calls("SYNO.Core.Group.create"); n != 1 || f.Group("tfacc-g") == nil {
			t.Errorf("the create arrived %d times and the group is %v; want one create that took effect", n, f.Group("tfacc-g"))
		}
	})

	t.Run("never sent", func(t *testing.T) {
		t.Parallel()

		f := thingFake(t)
		c := fakeClient(t, f)

		// Without a connection left open by the read, the write has to dial,
		// and with the fake stopped it cannot.
		f.Server.Config.SetKeepAlivesEnabled(false)

		if _, err := listThings(context.Background(), c); err != nil {
			t.Fatal(err)
		}

		f.Server.Close()

		err := c.Call(context.Background(), groupCreate, client.Params{"name": "tfacc-g", "description": ""}, nil)
		if transportCause(err) != client.CauseConnect || client.OutcomeUnknown(err) {
			t.Fatalf("error = %v, want a failed connection with a known outcome", err)
		}
	})
}

// The longer of the provider's timeout and the method's bounds an attempt.
func TestMethodTimeout(t *testing.T) {
	t.Parallel()

	const api = "SYNO.Test.Slow"

	f := dsmfake.New(t)
	f.AddAPI(api, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) {
			time.Sleep(7500 * time.Millisecond)
			return nil, 0
		})

	for name, tc := range map[string]struct {
		provider, method time.Duration
		cause            client.TransportCause
	}{
		"the method's is longer":   {5 * time.Second, 30 * time.Second, ""},
		"the provider's is longer": {30 * time.Second, 5 * time.Second, ""},
		"both are too short":       {5 * time.Second, 2500 * time.Millisecond, client.CauseTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := newClient(t, client.Config{
				Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true, Timeout: tc.provider,
			})

			m := client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Timeout: tc.method}
			if err := c.Call(context.Background(), m, nil, nil); transportCause(err) != tc.cause || (tc.cause == "" && err != nil) {
				t.Errorf("error = %v, want cause %q", err, tc.cause)
			}
		})
	}
}

// The log line of a request names it and says how it went, never what it
// carried.
func TestLog(t *testing.T) {
	t.Parallel()

	var (
		mu    sync.Mutex
		lines []map[string]any
	)

	f := thingFake(t)
	c := newClient(t, client.Config{
		Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true,
		Log: func(_ context.Context, _ string, fields map[string]any) {
			mu.Lock()
			defer mu.Unlock()

			lines = append(lines, fields)
		},
	})

	if _, err := listThings(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	f.LoseReplyOnce("SYNO.Test.Thing.list")

	if _, err := listThings(context.Background(), c); err == nil {
		t.Fatal("a lost reply gave no error")
	}

	mu.Lock()
	defer mu.Unlock()

	var methods []string

	for _, line := range lines {
		methods = append(methods, line["dsm_api"].(string)+"."+line["dsm_method"].(string))

		for field := range line {
			if !slices.Contains([]string{"dsm_api", "dsm_method", "dsm_version", "attempt", "duration_ms", "http_status", "reply_bytes", "transport_failure"}, field) {
				t.Errorf("a line carries %q", field)
			}
		}
	}

	if want := []string{"SYNO.API.Info.query", "SYNO.API.Auth.login", "SYNO.Test.Thing.list", "SYNO.Test.Thing.list"}; !slices.Equal(methods, want) {
		t.Fatalf("logged %v, want %v", methods, want)
	}

	if lines[2]["http_status"] != http.StatusOK || lines[3]["transport_failure"] != string(client.CauseEOF) {
		t.Errorf("logged %v, then %v", lines[2], lines[3])
	}
}

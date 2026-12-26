package client_test

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const canary = "canary-pw-5f3c9e"

func newClient(t *testing.T, cfg client.Config) *client.Client {
	t.Helper()

	c, err := client.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Signed out before the server it talks to stops: cleanups run last first.
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	return c
}

// thingAPI is a synthetic API: its list needs a session, as almost every method
// the provider calls does, and depends on no family.
const thingAPI = "SYNO.Test.Thing"

var thingList = client.Method{API: thingAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

// thingFake is a fake DSM that serves thingAPI.
func thingFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.AddAPI(thingAPI, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) {
			return map[string]any{"things": []map[string]any{{"name": "thing-7d1e", "uuid": "uuid-7d1e", "hidden": true}}}, 0
		})

	return f
}

// listThings returns the names of the things DSM has.
func listThings(ctx context.Context, c *client.Client) ([]string, error) {
	var reply struct {
		Things []struct {
			Name string `json:"name"`
		} `json:"things"`
	}
	if err := c.Call(ctx, thingList, nil, &reply); err != nil {
		return nil, err
	}

	var names []string
	for _, thing := range reply.Things {
		names = append(names, thing.Name)
	}

	return names, nil
}

func fakeClient(t *testing.T, f *dsmfake.Fake) *client.Client {
	t.Helper()

	return newClient(t, client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
	})
}

func TestEndpointValidation(t *testing.T) {
	cases := map[string]string{
		"":                                 "endpoint is required",
		"ftp://nas.example.com":            "must start with https:// or http://",
		"nas.example.com:5001":             "must start with https:// or http://",
		"https://":                         "has no host",
		"https://nas.example.com:5001/x":   "origin only",
		"https://nas.example.com:5001?a=b": "origin only",
		"https://nas.example.com:5001?":    "origin only",
		"https://nas.example.com:5001#a":   "origin only",
		"https://user:pw@nas.example.com":  "must not contain credentials",
	}

	for endpoint, want := range cases {
		_, err := client.New(client.Config{Endpoint: endpoint})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("New(%q) error = %v, want it to mention %q", endpoint, err, want)
		}
	}

	for _, endpoint := range []string{"https://nas.example.com:5001", "https://nas.example.com/", "http://nas.example.com:5000"} {
		if err := client.CheckEndpoint(endpoint); err != nil {
			t.Errorf("CheckEndpoint(%q) = %v", endpoint, err)
		}
	}
}

// An endpoint that carries userinfo must not be echoed: Go's parse error quotes
// the whole input, and without a scheme the user name reads as one.
func TestEndpointErrorDoesNotEchoInput(t *testing.T) {
	for _, endpoint := range []string{"https://admin:" + canary + "%zz@nas.example.com", "admin:" + canary + "@nas.example.com"} {
		err := client.CheckEndpoint(endpoint)
		if err == nil {
			t.Fatal("expected an error")
		}

		if strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), "admin") {
			t.Errorf("error echoes the endpoint: %v", err)
		}
	}
}

func TestCAFileAndInsecureConflict(t *testing.T) {
	_, err := client.New(client.Config{Endpoint: "https://nas.example.com", CAFile: "ca.pem", InsecureSkipVerify: true})
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error = %v", err)
	}
}

func TestTLSVerifiedByDefault(t *testing.T) {
	f := dsmfake.New(t)
	c := newClient(t, client.Config{Endpoint: f.URL()})

	_, err := c.APIInfo(context.Background(), nil)

	var transportErr *client.TransportError
	if !errors.As(err, &transportErr) || transportErr.Cause != client.CauseUnknownAuthority {
		t.Fatalf("error = %v, want an x509-unknown-authority TransportError", err)
	}
}

func TestCAFileIsTrusted(t *testing.T) {
	f := dsmfake.New(t)

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.Server.Certificate().Raw})
	if err := os.WriteFile(caFile, block, 0o600); err != nil {
		t.Fatal(err)
	}

	c := newClient(t, client.Config{Endpoint: f.URL(), CAFile: caFile})
	if _, err := c.APIInfo(context.Background(), nil); err != nil {
		t.Fatalf("APIInfo with ca_file: %v", err)
	}
}

func TestCAFileWithoutCertificates(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(caFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := client.New(client.Config{Endpoint: "https://nas.example.com", CAFile: caFile})
	if err == nil || !strings.Contains(err.Error(), "no PEM certificates") {
		t.Fatalf("error = %v", err)
	}
}

func TestHTTP1Only(t *testing.T) {
	var proto atomic.Int32

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proto.Store(int32(r.ProtoMajor)) //nolint:gosec // An HTTP major version: 1 or 2.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	c := newClient(t, client.Config{Endpoint: srv.URL, InsecureSkipVerify: true})
	if _, err := c.APIInfo(context.Background(), nil); err != nil {
		t.Fatalf("APIInfo: %v", err)
	}

	if got := proto.Load(); got != 1 {
		t.Fatalf("request used HTTP/%d, want HTTP/1.1", got)
	}
}

func TestRedirectIsNeverFollowed(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(target.Close)

	f := dsmfake.New(t)
	f.SetRedirect(target.URL + "/webapi/entry.cgi")
	c := fakeClient(t, f)

	_, err := c.APIInfo(context.Background(), nil)

	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || !httpErr.Redirect {
		t.Fatalf("error = %v, want a redirect HTTPError", err)
	}

	if hits.Load() != 0 {
		t.Fatal("the redirect target was contacted")
	}
}

// slowHandler answers after 2 s. It reads the body first: until it does, the
// server cannot see the client hang up, and Close would wait for it.
func slowHandler(_ http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)

	select {
	case <-time.After(2 * time.Second):
	case <-r.Context().Done():
	}
}

func TestAttemptTimeout(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(slowHandler))
	t.Cleanup(srv.Close)

	c := newClient(t, client.Config{Endpoint: srv.URL, InsecureSkipVerify: true, Timeout: 100 * time.Millisecond})

	_, err := c.APIInfo(context.Background(), nil)

	var transportErr *client.TransportError
	if !errors.As(err, &transportErr) || transportErr.Cause != client.CauseTimeout {
		t.Fatalf("error = %v, want a timeout TransportError", err)
	}
}

func TestEnvelopeDecoding(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		contentType string
		body        string
		check       func(error) bool
	}{
		{"missing success", 200, "application/json", `{"data":{}}`, func(err error) bool {
			var e *client.UnexpectedReplyError
			return errors.As(err, &e)
		}},
		{"failure without code", 200, "application/json", `{"success":false}`, func(err error) bool {
			var e *client.APIError
			return errors.As(err, &e) && e.Code == 0
		}},
		{"failure with code", 200, "application/json", `{"success":false,"error":{"code":105,"errors":{"anything":1}}}`, func(err error) bool {
			return client.ErrorCode(err) == 105 && client.InnerCodes(err) == nil
		}},
		{"failure with per-path codes", 200, "application/json", `{"success":false,"error":{"code":1100,"errors":[{"code":414,"path":"/s/d"}]}}`, func(err error) bool {
			return client.ErrorCode(err) == 1100 && slices.Equal(client.InnerCodes(err), []int{414})
		}},
		{"html with 200", 200, "text/html", `<html>crash</html>`, func(err error) bool {
			var e *client.CrashError
			return errors.As(err, &e)
		}},
		{"html with 502", 502, "text/html", `<html>bad gateway</html>`, func(err error) bool {
			var e *client.CrashError
			return errors.As(err, &e) && e.StatusCode == 502
		}},
		{"json with 500", 500, "application/json", `{}`, func(err error) bool {
			var e *client.HTTPError
			return errors.As(err, &e) && e.StatusCode == 500
		}},
		{"not json", 200, "application/json", `garbage`, func(err error) bool {
			var e *client.UnexpectedReplyError
			return errors.As(err, &e)
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			c := newClient(t, client.Config{Endpoint: srv.URL, InsecureSkipVerify: true})
			_, err := c.APIInfo(context.Background(), nil)

			if err == nil || !tc.check(err) {
				t.Fatalf("error = %v (%T)", err, err)
			}
		})
	}
}

// TestPasswordNeverInErrors drives every failure path with a canary password
// and checks no rendering of the error contains it.
func TestPasswordNeverInErrors(t *testing.T) {
	type scenario struct {
		name  string
		setup func(t *testing.T) client.Config
	}

	scenarios := []scenario{
		{"wrong password", func(t *testing.T) client.Config {
			t.Helper()

			f := thingFake(t)
			return client.Config{Endpoint: f.URL(), Username: f.Username, InsecureSkipVerify: true}
		}},
		{"untrusted certificate", func(t *testing.T) client.Config {
			t.Helper()

			f := thingFake(t)
			return client.Config{Endpoint: f.URL(), Username: f.Username}
		}},
		{"redirect", func(t *testing.T) client.Config {
			t.Helper()

			target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			t.Cleanup(target.Close)
			f := thingFake(t)
			f.SetRedirect(target.URL)
			return client.Config{Endpoint: f.URL(), Username: f.Username, InsecureSkipVerify: true}
		}},
		{"timeout", func(t *testing.T) client.Config {
			t.Helper()

			srv := httptest.NewTLSServer(http.HandlerFunc(slowHandler))
			t.Cleanup(srv.Close)
			return client.Config{Endpoint: srv.URL, Username: "tf-test", InsecureSkipVerify: true, Timeout: 100 * time.Millisecond}
		}},
		{"connection refused", func(t *testing.T) client.Config {
			t.Helper()

			srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			endpoint := srv.URL
			srv.Close()
			return client.Config{Endpoint: endpoint, Username: "tf-test", InsecureSkipVerify: true}
		}},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			cfg := sc.setup(t)
			cfg.Password = client.NewSecret(canary)
			c := newClient(t, cfg)

			_, err := listThings(context.Background(), c)
			if err == nil {
				t.Fatal("expected an error")
			}

			for _, rendered := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
				if strings.Contains(rendered, canary) {
					t.Fatalf("password leaked: %s", rendered)
				}
			}

			if !client.IsSafe(err) {
				t.Fatalf("error %T is not one of the client's safe error types", err)
			}
		})
	}
}

func TestSecretRendersRedacted(t *testing.T) {
	s := client.NewSecret(canary)
	wrapper := struct{ Password client.Secret }{s}

	for _, rendered := range []string{
		fmt.Sprint(s), fmt.Sprintf("%s|%v|%+v|%#v|%q|%x", s, s, s, s, s, s),
		fmt.Sprintf("%+v %#v", wrapper, wrapper),
	} {
		if strings.Contains(rendered, canary) {
			t.Fatalf("secret leaked: %s", rendered)
		}
	}
}

func TestShapeRecordingsHoldNoValues(t *testing.T) {
	f := thingFake(t)
	f.Password = canary

	dir := t.TempDir()
	c := newClient(t, client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(canary),
		InsecureSkipVerify: true,
		ShapeDir:           dir,
	})

	if _, err := listThings(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("no recordings written: %v", err)
	}

	var listShape string
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name())) //nolint:gosec // A recording this test wrote to its own temporary folder.
		if err != nil {
			t.Fatal(err)
		}

		text := string(raw)
		for _, value := range []string{canary, "thing-7d1e", "uuid-7d1e", "sid-1", "token-1", f.Username} {
			if strings.Contains(text, value) {
				t.Fatalf("%s contains the value %q", entry.Name(), value)
			}
		}

		if strings.HasPrefix(entry.Name(), "SYNO.Test.Thing.list") {
			listShape = text
		}
	}

	if !strings.Contains(listShape, `"uuid": "string"`) || !strings.Contains(listShape, `"hidden": "bool"`) {
		t.Fatalf("list recording lacks the expected shape:\n%s", listShape)
	}
}

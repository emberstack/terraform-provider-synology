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
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const canary = "canary-pw-5f3c9e"

func newClient(t *testing.T, cfg client.Config) *client.Client {
	t.Helper()

	c, err := client.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	return c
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
		"http://nas.example.com:5000":      "must use https",
		"https://":                         "has no host",
		"https://nas.example.com:5001/x":   "origin only",
		"https://nas.example.com:5001?a=b": "origin only",
		"https://user:pw@nas.example.com":  "must not contain credentials",
	}

	for endpoint, want := range cases {
		_, err := client.New(client.Config{Endpoint: endpoint})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("New(%q) error = %v, want it to mention %q", endpoint, err, want)
		}
	}

}

// A malformed endpoint with userinfo must not be echoed: Go's parse error
// quotes the whole input.
func TestEndpointParseErrorDoesNotEchoInput(t *testing.T) {
	_, err := client.New(client.Config{Endpoint: "https://admin:" + canary + "%zz@nas.example.com"})
	if err == nil {
		t.Fatal("expected an error")
	}

	if strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), "admin") {
		t.Fatalf("error echoes the endpoint: %v", err)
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
	if !errors.As(err, &transportErr) || transportErr.Cause != "x509-unknown-authority" {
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
	f.RedirectTo = target.URL + "/webapi/entry.cgi"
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
	if !errors.As(err, &transportErr) || !transportErr.Timeout {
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

func TestLoginIsLazy(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)

	if _, err := c.APIInfo(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	if f.Logins() != 0 {
		t.Fatal("reading the API list logged in")
	}

	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "desc": "Media", "uuid": "u-1", "hidden": false}}

	for range 3 {
		shares, err := share.List(context.Background(), c)
		if err != nil {
			t.Fatalf("share.List: %v", err)
		}

		if len(shares) != 1 || *shares[0].Name != "media" || *shares[0].Volume != "/volume1" {
			t.Fatalf("shares = %+v", shares)
		}
	}

	if f.Logins() != 1 {
		t.Fatalf("logins = %d, want 1", f.Logins())
	}
}

func TestReadIsReplayedOnceAfterSessionLoss(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)

	if _, err := share.List(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	f.FailOnce("SYNO.Core.Share.list", 119)

	if _, err := share.List(context.Background(), c); err != nil {
		t.Fatalf("share.List after 119: %v", err)
	}

	if f.Logins() != 2 {
		t.Fatalf("logins = %d, want 2", f.Logins())
	}
}

func TestOtherErrorsAreNotReplayed(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)

	f.FailOnce("SYNO.Core.Share.list", 105)

	_, err := share.List(context.Background(), c)
	if client.ErrorCode(err) != 105 {
		t.Fatalf("error = %v, want code 105", err)
	}

	if f.Calls("SYNO.Core.Share.list") != 1 {
		t.Fatalf("calls = %d, want 1", f.Calls("SYNO.Core.Share.list"))
	}
}

func TestRejectedSignInIsLatched(t *testing.T) {
	f := dsmfake.New(t)
	c := newClient(t, client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret("wrong"),
		InsecureSkipVerify: true,
	})

	for range 5 {
		_, err := share.List(context.Background(), c)

		var authErr *client.AuthError
		if !errors.As(err, &authErr) || authErr.Code != 400 {
			t.Fatalf("error = %v, want AuthError 400", err)
		}
	}

	if f.Logins() != 1 {
		t.Fatalf("logins = %d, want 1: a rejected password must not be retried", f.Logins())
	}
}

func TestTwoFactorAccountsAreRefusedClearly(t *testing.T) {
	for _, code := range []int{403, 406} {
		f := dsmfake.New(t)
		f.LoginCode = code
		c := fakeClient(t, f)

		_, err := share.List(context.Background(), c)
		if err == nil || !strings.Contains(err.Error(), "2-factor") {
			t.Fatalf("code %d: error = %v, want a 2-factor explanation", code, err)
		}
	}
}

func TestMissingCredentials(t *testing.T) {
	f := dsmfake.New(t)
	c := newClient(t, client.Config{Endpoint: f.URL(), InsecureSkipVerify: true})

	_, err := share.List(context.Background(), c)

	var configErr *client.ConfigError
	if !errors.As(err, &configErr) {
		t.Fatalf("error = %v, want ConfigError", err)
	}

	if f.Logins() != 0 {
		t.Fatal("logged in without credentials")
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
			f := dsmfake.New(t)
			return client.Config{Endpoint: f.URL(), Username: f.Username, InsecureSkipVerify: true}
		}},
		{"untrusted certificate", func(t *testing.T) client.Config {
			f := dsmfake.New(t)
			return client.Config{Endpoint: f.URL(), Username: f.Username}
		}},
		{"redirect", func(t *testing.T) client.Config {
			target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			t.Cleanup(target.Close)
			f := dsmfake.New(t)
			f.RedirectTo = target.URL
			return client.Config{Endpoint: f.URL(), Username: f.Username, InsecureSkipVerify: true}
		}},
		{"timeout", func(t *testing.T) client.Config {
			srv := httptest.NewTLSServer(http.HandlerFunc(slowHandler))
			t.Cleanup(srv.Close)
			return client.Config{Endpoint: srv.URL, Username: "tf-test", InsecureSkipVerify: true, Timeout: 100 * time.Millisecond}
		}},
		{"connection refused", func(t *testing.T) client.Config {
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

			_, err := share.List(context.Background(), c)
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
	f := dsmfake.New(t)
	f.Password = canary
	f.Shares = []map[string]any{{"name": "share-name-7d1e", "vol_path": "/volume1", "uuid": "uuid-7d1e", "hidden": true}}

	dir := t.TempDir()
	c := newClient(t, client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(canary),
		InsecureSkipVerify: true,
		ShapeDir:           dir,
	})

	if _, err := share.List(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("no recordings written: %v", err)
	}

	var shareShape string
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name())) //nolint:gosec // A recording this test wrote to its own temporary folder.
		if err != nil {
			t.Fatal(err)
		}

		text := string(raw)
		for _, value := range []string{canary, "share-name-7d1e", "uuid-7d1e", "sid-1", "token-1", f.Username} {
			if strings.Contains(text, value) {
				t.Fatalf("%s contains the value %q", entry.Name(), value)
			}
		}

		if strings.HasPrefix(entry.Name(), "SYNO.Core.Share.list") {
			shareShape = text
		}
	}

	if !strings.Contains(shareShape, `"vol_path": "string"`) || !strings.Contains(shareShape, `"hidden": "bool"`) {
		t.Fatalf("share recording lacks the expected shape:\n%s", shareShape)
	}
}

func TestCloseAllLogsOut(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)

	if _, err := share.List(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	client.CloseAll(time.Second)

	if f.Logouts() != 1 {
		t.Fatalf("logouts = %d, want 1", f.Logouts())
	}
}

// A DSM that offers no Auth v7 is refused before any password is sent.
func TestAuthWithoutV7IsRefusedClearly(t *testing.T) {
	f := dsmfake.New(t)
	f.APIs["SYNO.API.Auth"] = dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 6}
	c := fakeClient(t, f)

	_, err := share.List(context.Background(), c)

	var unsupported *client.UnsupportedAPIError
	if !errors.As(err, &unsupported) || !strings.Contains(err.Error(), "needs version 7") {
		t.Fatalf("err = %v, want the unsupported-version error", err)
	}

	if f.Logins() != 0 {
		t.Fatal("a login was sent to a DSM without Auth v7")
	}
}

var groupCreate = client.Method{API: "SYNO.Core.Group", Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Checks: []client.Check{{Param: "name", Is: client.IsName}}}

// A write DSM answers with a session error is never sent again: its outcome
// is unknown, and the caller reads DSM back.
func TestWriteIsNotReplayedAfterSessionLoss(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)

	f.FailAfterOnce("SYNO.Core.Group.create", 119)

	err := c.Call(context.Background(), groupCreate, client.Params{"name": "tfacc-g", "description": ""}, nil)
	if client.ErrorCode(err) != 119 || !client.OutcomeUnknown(err) {
		t.Fatalf("error = %v, want code 119 with an unknown outcome", err)
	}

	if n := f.Calls("SYNO.Core.Group.create"); n != 1 || f.Group("tfacc-g") == nil {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// Isolated session drops never stop the client: each successful call ends
// the run. A drop on a write then still reports the write's own outcome.
func TestIsolatedSessionDropsAreNotLatched(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	for range 5 {
		f.FailOnce("SYNO.Core.Share.list", 119)

		if _, err := share.List(ctx, c); err != nil {
			t.Fatalf("share.List after an isolated drop: %v", err)
		}
	}

	f.FailAfterOnce("SYNO.Core.Group.create", 119)

	err := c.Call(ctx, groupCreate, client.Params{"name": "tfacc-g", "description": ""}, nil)
	if client.ErrorCode(err) != 119 || !client.OutcomeUnknown(err) {
		t.Fatalf("error = %v, want the write's own code 119", err)
	}

	if _, err := share.List(ctx, c); err != nil {
		t.Fatalf("reading back after the write: %v", err)
	}
}

// A session that DSM drops on every call stops the client after a few
// sign-ins, instead of signing in for ever.
func TestSessionDropsInARowAreLatched(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	for range 10 {
		f.FailOnce("SYNO.Core.Share.list", 119)
	}

	var err error
	for range 3 {
		_, err = share.List(ctx, c)
	}

	var lost *client.SessionLostError
	if !errors.As(err, &lost) || client.OutcomeUnknown(err) {
		t.Fatalf("error = %v, want a SessionLostError", err)
	}

	if f.Logins() > 4 {
		t.Fatalf("signed in %d times", f.Logins())
	}
}

// A sign-in that fails before a write leaves the write's outcome known: it
// was never sent.
func TestFailedSignInBeforeAWriteIsNotAnUnknownOutcome(t *testing.T) {
	f := dsmfake.New(t)
	c := newClient(t, client.Config{Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret("wrong"), InsecureSkipVerify: true})

	err := c.Call(context.Background(), groupCreate, client.Params{"name": "tfacc-g", "description": ""}, nil)

	var authErr *client.AuthError
	if !errors.As(err, &authErr) || client.OutcomeUnknown(err) || !client.IsSafe(err) {
		t.Fatalf("error = %v, want a safe AuthError with a known outcome", err)
	}

	if f.Calls("SYNO.Core.Group.create") != 0 {
		t.Fatal("the create was sent")
	}
}

// Printing a client that holds a session shows none of its secrets.
func TestClientPrintsNoSecrets(t *testing.T) {
	f := dsmfake.New(t)
	f.Password = canary
	c := fakeClient(t, f)

	if _, err := share.List(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	for _, rendered := range []string{fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c)} {
		if strings.Contains(rendered, canary) || strings.Contains(rendered, "sid-") || strings.Contains(rendered, "token-") {
			t.Fatalf("a secret leaked: %s", rendered)
		}
	}
}

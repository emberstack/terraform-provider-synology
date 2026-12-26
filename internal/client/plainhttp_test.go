package client_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Over an http:// endpoint the API list, a sign-in and a read work as they do
// over TLS.
func TestPlainHTTPSession(t *testing.T) {
	t.Parallel()

	f := thingFake(t)

	plain := httptest.NewServer(f.Server.Config.Handler)
	t.Cleanup(plain.Close)

	c := newClient(t, client.Config{Endpoint: plain.URL, Username: f.Username, Password: client.NewSecret(f.Password)})

	things, err := listThings(context.Background(), c)
	if err != nil || !slices.Equal(things, []string{"thing-7d1e"}) {
		t.Fatalf("things = %v, %v", things, err)
	}

	if lists, logins := f.Calls("SYNO.API.Info.query"), f.Logins(); lists != 1 || logins != 1 {
		t.Errorf("%d API lists and %d sign-ins, want 1 of each", lists, logins)
	}
}

// A DSM that sends plain HTTP elsewhere, as it does when it redirects to its
// HTTPS port, is reported and not followed, and never sees the password.
func TestPlainHTTPRedirect(t *testing.T) {
	t.Parallel()

	var followed atomic.Int32

	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Add(1) }))
	t.Cleanup(target.Close)

	var (
		mu   sync.Mutex
		apis []string
	)

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()

		if r.Form.Has("passwd") {
			t.Error("the password was sent to an origin that only redirects")
		}

		mu.Lock()
		apis = append(apis, r.Form.Get("api"))
		mu.Unlock()

		http.Redirect(w, r, target.URL+"/webapi/entry.cgi", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)

	c := newClient(t, client.Config{Endpoint: origin.URL, Username: "tf-test", Password: client.NewSecret(canary)})

	_, err := listThings(context.Background(), c)

	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || !httpErr.Redirect || httpErr.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("error = %v, want an HTTPError for the redirect", err)
	}

	if n := followed.Load(); n != 0 {
		t.Errorf("the redirect's target got %d requests, want none", n)
	}

	mu.Lock()
	defer mu.Unlock()

	if !slices.Equal(apis, []string{"SYNO.API.Info"}) {
		t.Errorf("the origin was asked for %q, want the API list only", apis)
	}
}

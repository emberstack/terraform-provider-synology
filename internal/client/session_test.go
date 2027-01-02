package client_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestLoginIsLazy(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)

	if _, err := c.APIInfo(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	if f.Logins() != 0 {
		t.Fatal("reading the API list logged in")
	}

	for range 3 {
		things, err := listThings(context.Background(), c)
		if err != nil {
			t.Fatalf("the read: %v", err)
		}

		if !slices.Equal(things, []string{"thing-7d1e"}) {
			t.Fatalf("things = %v", things)
		}
	}

	if f.Logins() != 1 {
		t.Fatalf("logins = %d, want 1", f.Logins())
	}
}

func TestReadIsReplayedOnceAfterSessionLoss(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)

	if _, err := listThings(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	f.FailOnce("SYNO.Test.Thing.list", 119)

	if _, err := listThings(context.Background(), c); err != nil {
		t.Fatalf("the read after 119: %v", err)
	}

	if f.Logins() != 2 {
		t.Fatalf("logins = %d, want 2", f.Logins())
	}
}

func TestOtherErrorsAreNotReplayed(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)

	f.FailOnce("SYNO.Test.Thing.list", 105)

	_, err := listThings(context.Background(), c)
	if client.ErrorCode(err) != 105 {
		t.Fatalf("error = %v, want code 105", err)
	}

	if f.Calls("SYNO.Test.Thing.list") != 1 {
		t.Fatalf("calls = %d, want 1", f.Calls("SYNO.Test.Thing.list"))
	}
}

// thingListRenewing is thingList with 105 as a code DSM answers a session
// it otherwise serves, as Surveillance Station does on its camera APIs.
var thingListRenewing = client.Method{
	API: thingList.API, Name: thingList.Name, Versions: thingList.Versions, Format: thingList.Format, Kind: thingList.Kind,
	SessionCodes: []int{105},
}

// A read answered one of its SessionCodes is sent once more, in a fresh
// session; once only, so a code the new session gets too is reported.
func TestSessionCodesRenewTheSessionOnce(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	f.FailOnce("SYNO.Test.Thing.list", 105)

	if err := c.Call(ctx, thingListRenewing, nil, nil); err != nil {
		t.Fatalf("the read after 105: %v", err)
	}

	if f.Logins() != 2 || f.Calls("SYNO.Test.Thing.list") != 2 {
		t.Fatalf("logins = %d, calls = %d; want 2 and 2", f.Logins(), f.Calls("SYNO.Test.Thing.list"))
	}

	f.FailOnce("SYNO.Test.Thing.list", 105)
	f.FailOnce("SYNO.Test.Thing.list", 105)

	if err := c.Call(ctx, thingListRenewing, nil, nil); client.ErrorCode(err) != 105 {
		t.Fatalf("error = %v, want code 105 from the fresh session too", err)
	}

	if f.Logins() != 3 || f.Calls("SYNO.Test.Thing.list") != 4 {
		t.Fatalf("logins = %d, calls = %d; want 3 and 4", f.Logins(), f.Calls("SYNO.Test.Thing.list"))
	}
}

// A renewed session is not a lost one: however often the code comes, the
// client never latches, and an account that lacks the permission keeps
// getting the code itself.
func TestSessionCodesAreNotLatched(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	for range 12 {
		f.FailOnce("SYNO.Test.Thing.list", 105)
	}

	for range 6 {
		if err := c.Call(ctx, thingListRenewing, nil, nil); client.ErrorCode(err) != 105 {
			t.Fatalf("error = %v, want code 105", err)
		}
	}

	if err := c.Call(ctx, thingListRenewing, nil, nil); err != nil {
		t.Fatalf("the read once DSM serves the session: %v", err)
	}
}

// Close signs out the session a SessionCode renewed as well as the current
// one: DSM still holds it.
func TestCloseSignsOutRenewedSessions(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	f.FailOnce("SYNO.Test.Thing.list", 105)

	if err := c.Call(ctx, thingListRenewing, nil, nil); err != nil {
		t.Fatalf("the read after 105: %v", err)
	}

	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}

	if f.Logins() != 2 || f.Logouts() != 2 {
		t.Fatalf("logins = %d, logouts = %d; want 2 and 2", f.Logins(), f.Logouts())
	}
}

// A write answered one of its SessionCodes is never sent again.
func TestSessionCodesDoNotReplayWrites(t *testing.T) {
	f := dsmfake.New(t)
	c := fakeClient(t, f)

	create := groupCreate
	create.SessionCodes = []int{105}

	f.FailOnce("SYNO.Core.Group.create", 105)

	err := c.Call(context.Background(), create, client.Params{"name": "tfacc-g", "description": ""}, nil)
	if client.ErrorCode(err) != 105 || f.Calls("SYNO.Core.Group.create") != 1 {
		t.Fatalf("error = %v after %d creates, want code 105 after one", err, f.Calls("SYNO.Core.Group.create"))
	}
}

func TestRejectedSignInIsLatched(t *testing.T) {
	f := thingFake(t)
	c := newClient(t, client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret("wrong"),
		InsecureSkipVerify: true,
	})

	for range 5 {
		_, err := listThings(context.Background(), c)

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
		f := thingFake(t)
		f.SetLoginCode(code)
		c := fakeClient(t, f)

		_, err := listThings(context.Background(), c)
		if err == nil || !strings.Contains(err.Error(), "2-factor") {
			t.Fatalf("code %d: error = %v, want a 2-factor explanation", code, err)
		}
	}
}

func TestMissingCredentials(t *testing.T) {
	f := thingFake(t)
	c := newClient(t, client.Config{Endpoint: f.URL(), InsecureSkipVerify: true})

	_, err := listThings(context.Background(), c)

	var configErr *client.ConfigError
	if !errors.As(err, &configErr) {
		t.Fatalf("error = %v, want ConfigError", err)
	}

	if f.Logins() != 0 {
		t.Fatal("logged in without credentials")
	}
}

func TestCloseAllLogsOut(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)

	if _, err := listThings(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	client.CloseAll(time.Second)

	if f.Logouts() != 1 {
		t.Fatalf("logouts = %d, want 1", f.Logouts())
	}
}

// A DSM that offers no Auth v7 is refused before any password is sent.
func TestAuthWithoutV7IsRefusedClearly(t *testing.T) {
	f := thingFake(t)
	f.SetAPI("SYNO.API.Auth", dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 6})
	c := fakeClient(t, f)

	_, err := listThings(context.Background(), c)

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
	f := thingFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	for range 5 {
		f.FailOnce("SYNO.Test.Thing.list", 119)

		if _, err := listThings(ctx, c); err != nil {
			t.Fatalf("the read after an isolated drop: %v", err)
		}
	}

	f.FailAfterOnce("SYNO.Core.Group.create", 119)

	err := c.Call(ctx, groupCreate, client.Params{"name": "tfacc-g", "description": ""}, nil)
	if client.ErrorCode(err) != 119 || !client.OutcomeUnknown(err) {
		t.Fatalf("error = %v, want the write's own code 119", err)
	}

	if _, err := listThings(ctx, c); err != nil {
		t.Fatalf("reading back after the write: %v", err)
	}
}

// A session that DSM drops on every call stops the client after a few
// sign-ins, instead of signing in for ever.
func TestSessionDropsInARowAreLatched(t *testing.T) {
	f := thingFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	for range 10 {
		f.FailOnce("SYNO.Test.Thing.list", 119)
	}

	var err error
	for range 3 {
		_, err = listThings(ctx, c)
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
	f := thingFake(t)
	f.Password = canary
	c := fakeClient(t, f)

	if _, err := listThings(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	for _, rendered := range []string{fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c)} {
		if strings.Contains(rendered, canary) || strings.Contains(rendered, "sid-") || strings.Contains(rendered, "token-") {
			t.Fatalf("a secret leaked: %s", rendered)
		}
	}
}

// Callers that arrive during a sign-in share it, and none of them signs in
// again when DSM rejects the password.
func TestConcurrentCallsShareOneSignIn(t *testing.T) {
	t.Parallel()

	for name, wrong := range map[string]bool{"accepted": false, "rejected": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := thingFake(t)

			password := f.Password
			if wrong {
				password = "wrong"
			}

			c := newClient(t, client.Config{Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(password), InsecureSkipVerify: true})

			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					if _, err := listThings(context.Background(), c); (err != nil) != wrong {
						t.Errorf("error = %v", err)
					}
				})
			}
			wg.Wait()

			if f.Logins() != 1 || f.Calls("SYNO.API.Info.query") != 1 {
				t.Errorf("%d sign-ins and %d API lists, want 1 of each", f.Logins(), f.Calls("SYNO.API.Info.query"))
			}
		})
	}
}

// Callers waiting on a DSM that does not answer fail together, after one
// timeout, and one whose context ends does not wait even for that.
func TestUnreachableDSMFailsWaitersTogether(t *testing.T) {
	t.Parallel()

	var requests atomic.Int32

	// It reads the body first, as slowHandler does, and never answers.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests.Add(1)

		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	const (
		attempt = 5 * time.Second
		// Well under attempt, and generous for a slow machine.
		bound = 2500 * time.Millisecond
	)

	c := newClient(t, client.Config{Endpoint: srv.URL, Username: "tf-test", Password: client.NewSecret(canary), InsecureSkipVerify: true, Timeout: attempt})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	started := time.Now()

	// The caller that starts the fetch gives up first.
	if _, err := listThings(ctx, c); transportCause(err) != client.CauseTimeout || client.OutcomeUnknown(err) {
		t.Errorf("error = %v, want a timeout before anything was sent", err)
	}

	if waited := time.Since(started); waited > bound {
		t.Errorf("a caller whose context ended waited %s", waited)
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := listThings(context.Background(), c); transportCause(err) != client.CauseTimeout {
				t.Errorf("error = %v, want a timeout", err)
			}
		})
	}
	wg.Wait()

	if n := requests.Load(); n != 1 {
		t.Errorf("%d requests, want 1 shared by every caller", n)
	}
}

// An adopted password is the one the client signs in and confirms with, and
// what DSM refused the old one no longer counts.
func TestAdoptPassword(t *testing.T) {
	t.Parallel()

	f := thingFake(t)
	c := newClient(t, client.Config{Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret("old"), InsecureSkipVerify: true})
	ctx := context.Background()

	var authErr *client.AuthError
	if _, err := listThings(ctx, c); !errors.As(err, &authErr) {
		t.Fatalf("error = %v, want an AuthError", err)
	}

	c.AdoptPassword(client.NewSecret(f.Password))

	if _, err := listThings(ctx, c); err != nil {
		t.Fatalf("after the adoption: %v", err)
	}

	// The account's password changes while the session lives on: the old one
	// is refused, once, until the new one is adopted.
	f.Password = "newer"

	for range 2 {
		if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 3121 {
			t.Fatalf("confirming with the old password answered %v, want code 3121", err)
		}
	}

	c.AdoptPassword(client.NewSecret("newer"))

	if _, err := c.ConfirmPassword(ctx); err != nil {
		t.Fatalf("confirming with the adopted password: %v", err)
	}

	if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 2 {
		t.Errorf("%d confirmations reached DSM, want 2", n)
	}

	f.FailOnce("SYNO.Test.Thing.list", 119)

	if _, err := listThings(ctx, c); err != nil {
		t.Fatalf("signing in again with the adopted password: %v", err)
	}

	if f.Logins() != 3 {
		t.Errorf("%d sign-ins, want 3: one refused, two accepted", f.Logins())
	}
}

// A sign-in DSM refuses while the password is being replaced sent the old one:
// the new one gets a sign-in at once, and only one.
func TestAdoptPasswordDuringSignIn(t *testing.T) {
	t.Parallel()

	for name, refused := range map[string]bool{"the new password is accepted": false, "the new password is refused too": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, sent := adoptingClient(t, refused)

			for range 2 {
				_, err := listThings(context.Background(), c)

				var authErr *client.AuthError
				if refused && !errors.As(err, &authErr) || !refused && err != nil {
					t.Errorf("error = %v; the new password refused: %t", err, refused)
				}
			}

			if got := sent(); !slices.Equal(got, []string{"old", "new"}) {
				t.Errorf("signed in with %q, want the old password once, then the new one once", got)
			}
		})
	}
}

// adoptingClient returns a client whose password is replaced while its first
// sign-in is on its way, on a DSM that refuses the old one, and the new one too
// when refuseNew is set; sent returns the passwords DSM was sent.
func adoptingClient(t *testing.T, refuseNew bool) (c *client.Client, sent func() []string) {
	t.Helper()

	var (
		mu        sync.Mutex
		passwords []string
	)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()

		password := r.PostForm.Get("passwd")
		if password != "" {
			mu.Lock()
			passwords = append(passwords, password)
			mu.Unlock()
		}

		switch {
		case r.PostForm.Get("api") == "SYNO.API.Info":
			_, _ = io.WriteString(w, `{"success":true,"data":{"SYNO.API.Info":{"path":"query.cgi","minVersion":1,"maxVersion":1},`+
				`"SYNO.API.Auth":{"path":"entry.cgi","minVersion":1,"maxVersion":7},`+
				`"SYNO.Test.Thing":{"path":"entry.cgi","minVersion":1,"maxVersion":1,"requestFormat":"JSON"}}}`)
		case password == "old":
			c.AdoptPassword(client.NewSecret("new"))
			_, _ = io.WriteString(w, `{"success":false,"error":{"code":400}}`)
		case password != "" && refuseNew:
			_, _ = io.WriteString(w, `{"success":false,"error":{"code":400}}`)
		case r.PostForm.Get("method") == "login":
			_, _ = io.WriteString(w, `{"success":true,"data":{"sid":"sid-1","synotoken":"token-1"}}`)
		default:
			_, _ = io.WriteString(w, `{"success":true,"data":{"things":[]}}`)
		}
	}))
	t.Cleanup(srv.Close)

	c = newClient(t, client.Config{Endpoint: srv.URL, Username: "tf-test", Password: client.NewSecret("old"), InsecureSkipVerify: true})

	return c, func() []string {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(passwords)
	}
}

// A sign-in needs the password the fake's user table holds for the account, so
// a password changed there, by whoever, is the one the next sign-in needs.
func TestSignInFollowsTheUserTable(t *testing.T) {
	t.Parallel()

	f := thingFake(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1030, "description": "", "email": ""})
	c := fakeClient(t, f)
	ctx := context.Background()

	if _, err := listThings(ctx, c); err != nil {
		t.Fatalf("before the change: %v", err)
	}

	f.SetUserPassword(f.Username, "changed")
	f.FailOnce("SYNO.Test.Thing.list", 119)

	var authErr *client.AuthError
	if _, err := listThings(ctx, c); !errors.As(err, &authErr) || authErr.Code != 400 {
		t.Fatalf("signing in with the old password: %v, want an AuthError 400", err)
	}

	c.AdoptPassword(client.NewSecret("changed"))

	if _, err := listThings(ctx, c); err != nil {
		t.Fatalf("signing in with the changed password: %v", err)
	}
}

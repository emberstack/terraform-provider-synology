package client_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const confirmedAPI = "SYNO.Test.Confirmed"

// confirmedFake serves confirmedAPI, whose write succeeds only with a
// confirmation token its session was issued.
func confirmedFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.AddAPI(confirmedAPI, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(f *dsmfake.Fake, r dsmfake.Request) (any, int) {
			if !f.Confirmed(r) {
				return nil, 4804
			}

			return nil, 0
		})

	return f
}

var confirmedWrite = client.Method{
	API: confirmedAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
	Checks: []client.Check{{Param: "name", Is: client.IsName}},
}

// The token travels as a top-level parameter of the next write, as a JSON
// string, and is good for one write.
func TestConfirmPassword(t *testing.T) {
	t.Parallel()

	f := confirmedFake(t)
	shapes := t.TempDir()
	c := newClient(t, client.Config{
		Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true,
		ShapeDir: shapes, WritePrefix: "tfacc-",
	})
	ctx := context.Background()

	token, err := c.ConfirmPassword(ctx)
	if err != nil || token.IsZero() {
		t.Fatalf("ConfirmPassword: %v", err)
	}

	if s := fmt.Sprintf("%v %s %+v %#v", token, token, token, token); strings.Count(s, "[redacted]") != 4 {
		t.Errorf("the token prints as %q", s)
	}

	p := client.Params{"name": "tfacc-a", client.ConfirmParam: token}
	if err := c.Call(ctx, confirmedWrite, p, nil); err != nil {
		t.Fatalf("write with the token: %v", err)
	}

	if err := c.Call(ctx, confirmedWrite, p, nil); client.ErrorCode(err) != 4804 {
		t.Errorf("a second write with the same token answered %v; the fake takes each token once", err)
	}

	if err := c.Call(ctx, confirmedWrite, client.Params{"name": "tfacc-a"}, nil); client.ErrorCode(err) != 4804 {
		t.Errorf("a write without a token answered %v", err)
	}

	// Recordings keep the parameter names and the reply's types, never the
	// password or the token.
	entries, _ := os.ReadDir(shapes)
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(shapes, e.Name())) //nolint:gosec // A recording this test wrote to its own temporary folder.
		if err != nil {
			t.Fatal(err)
		}

		if strings.Contains(string(raw), f.Password) {
			t.Errorf("%s holds the password", e.Name())
		}

		var doc struct {
			RequestKeys []string `json:"request_keys"`
			Response    any      `json:"response"`
		}
		_ = json.Unmarshal(raw, &doc)

		if strings.HasPrefix(e.Name(), "SYNO.Core.User.PasswordConfirm.") && !slices.Contains(doc.RequestKeys, "password") {
			t.Errorf("%s does not record the password key", e.Name())
		}

		if want := `{"data":{"SynoConfirmPWToken":"string"},"success":"bool"}`; strings.HasPrefix(e.Name(), "SYNO.Core.User.PasswordConfirm.auth.v2.ok") {
			if got, _ := json.Marshal(doc.Response); string(got) != want {
				t.Errorf("%s records %s, want %s", e.Name(), got, want)
			}
		}
	}

	if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), "SYNO.Core.User.PasswordConfirm.") }) {
		t.Error("the confirmation was not recorded")
	}
}

// A confirmation is never cached: each call asks DSM.
func TestConfirmPasswordIsNotCached(t *testing.T) {
	t.Parallel()

	f := confirmedFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	for range 2 {
		if _, err := c.ConfirmPassword(ctx); err != nil {
			t.Fatal(err)
		}
	}

	if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 2 {
		t.Errorf("%d confirmations reached DSM, want 2", n)
	}
}

// A refused confirmation is kept, so a run costs at most one; a lost session
// is not a refusal.
func TestConfirmPasswordRefusalIsLatched(t *testing.T) {
	t.Parallel()

	f := confirmedFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	f.FailOnce("SYNO.Core.User.PasswordConfirm.auth", 119)
	f.FailOnce("SYNO.Core.User.PasswordConfirm.auth", 119)

	if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 119 {
		t.Fatalf("a lost session twice answered %v", err)
	}

	if _, err := c.ConfirmPassword(ctx); err != nil {
		t.Fatalf("after lost sessions, the next confirmation failed: %v", err)
	}

	f.FailOnce("SYNO.Core.User.PasswordConfirm.auth", 3121)

	_, first := c.ConfirmPassword(ctx)
	_, second := c.ConfirmPassword(ctx)

	if client.ErrorCode(first) != 3121 || client.ErrorCode(second) != 3121 {
		t.Errorf("refusal answered %v, then %v; want 3121 both times", first, second)
	}

	if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 4 {
		t.Errorf("%d confirmations reached DSM, want 4: two lost, one good, one refused", n)
	}

	// Sign-in and other calls are unaffected.
	if err := c.Call(ctx, confirmedWrite, client.Params{"name": "x"}, nil); client.ErrorCode(err) != 4804 {
		t.Errorf("a write after the refusal answered %v", err)
	}
}

// DSM answers a wrong password with 3121. The latch is what this tests.
func TestConfirmPasswordWrongPassword(t *testing.T) {
	t.Parallel()

	f := confirmedFake(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	// Sign in first, then let the fake's account password change, as when
	// someone changes it in DSM during a run.
	if err := c.Call(ctx, confirmedWrite, client.Params{"name": "x"}, nil); client.ErrorCode(err) != 4804 {
		t.Fatalf("sign-in: %v", err)
	}

	f.Password = "changed"

	if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 3121 {
		t.Errorf("a wrong password answered %v", err)
	}

	if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 3121 || f.Calls("SYNO.Core.User.PasswordConfirm.auth") != 1 {
		t.Errorf("the refusal was not latched: %v", err)
	}
}

func TestConfirmPasswordWithoutCredentials(t *testing.T) {
	t.Parallel()

	f := confirmedFake(t)
	c := newClient(t, client.Config{Endpoint: f.URL(), InsecureSkipVerify: true})

	if _, err := c.ConfirmPassword(context.Background()); err == nil || !strings.Contains(err.Error(), "credentials are not set") {
		t.Errorf("without credentials: %v", err)
	}
}

// A busy or unstable DSM refused nothing: the next confirmation asks again.
func TestConfirmPasswordTransientIsNotLatched(t *testing.T) {
	t.Parallel()

	for _, code := range []int{117, 100} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			t.Parallel()

			f := confirmedFake(t)
			c := fakeClient(t, f)
			ctx := context.Background()

			f.FailOnce("SYNO.Core.User.PasswordConfirm.auth", code)

			if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != code {
				t.Fatalf("the failed confirmation answered %v, want code %d", err, code)
			}

			if _, err := c.ConfirmPassword(ctx); err != nil {
				t.Fatalf("the confirmation after code %d failed: %v", code, err)
			}

			if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 2 {
				t.Errorf("%d confirmations reached DSM, want 2", n)
			}
		})
	}
}

// A busy answer to the sign-in a confirmation needs refused no password, nor
// did an error of the API list fetched before it: the next confirmation asks
// DSM. The sign-in comes first, or after DSM ended the session the
// confirmation was sent in; the API list comes first, as after ReloadAPIs.
func TestConfirmPasswordBusySignInIsNotLatched(t *testing.T) {
	t.Parallel()

	for name, lost := range map[string]bool{"first sign-in": false, "after a lost session": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := confirmedFake(t)
			c := fakeClient(t, f)
			ctx := context.Background()

			sent := 0

			if lost {
				if err := c.Call(ctx, confirmedWrite, client.Params{"name": "x"}, nil); client.ErrorCode(err) != 4804 {
					t.Fatalf("sign-in: %v", err)
				}

				f.FailOnce("SYNO.Core.User.PasswordConfirm.auth", 119)

				sent = 1
			}

			f.SetLoginCode(117)

			if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 117 {
				t.Fatalf("the busy sign-in answered %v, want code 117", err)
			}

			if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != sent {
				t.Fatalf("%d confirmations reached DSM, want %d", n, sent)
			}

			f.SetLoginCode(0)

			if _, err := c.ConfirmPassword(ctx); err != nil {
				t.Fatalf("the confirmation after a busy sign-in failed: %v", err)
			}

			if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != sent+1 {
				t.Errorf("%d confirmations reached DSM, want %d", n, sent+1)
			}
		})
	}

	t.Run("API list", func(t *testing.T) {
		t.Parallel()

		f := confirmedFake(t)
		c := fakeClient(t, f)
		ctx := context.Background()

		// The fake's handle() answers SYNO.API.Info before FailOnce applies,
		// so the list fails by advertising no version of its own query.
		info := f.APIs["SYNO.API.Info"]
		broken := info
		broken.MaxVersion = 0
		f.SetAPI("SYNO.API.Info", broken)

		if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 104 {
			t.Fatalf("the failed API list answered %v, want code 104", err)
		}

		if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 0 {
			t.Fatalf("%d confirmations reached DSM, want 0", n)
		}

		f.SetAPI("SYNO.API.Info", info)

		if _, err := c.ConfirmPassword(ctx); err != nil {
			t.Fatalf("the confirmation after an API list error failed: %v", err)
		}

		if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 1 {
			t.Errorf("%d confirmations reached DSM, want 1", n)
		}
	})
}

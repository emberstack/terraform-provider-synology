package client_test

import (
	"context"
	"encoding/json"
	"errors"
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

	f.FailOnce("SYNO.Core.User.PasswordConfirm.auth", 400)

	_, first := c.ConfirmPassword(ctx)
	_, second := c.ConfirmPassword(ctx)

	if client.ErrorCode(first) != 400 || client.ErrorCode(second) != 400 {
		t.Errorf("refusal answered %v, then %v; want 400 both times", first, second)
	}

	if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 4 {
		t.Errorf("%d confirmations reached DSM, want 4: two lost, one good, one refused", n)
	}

	// Sign-in and other calls are unaffected.
	if err := c.Call(ctx, confirmedWrite, client.Params{"name": "x"}, nil); client.ErrorCode(err) != 4804 {
		t.Errorf("a write after the refusal answered %v", err)
	}
}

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

	if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 400 {
		t.Errorf("a wrong password answered %v", err)
	}

	if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 400 || f.Calls("SYNO.Core.User.PasswordConfirm.auth") != 1 {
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

const uploadAPI = "SYNO.Test.Upload"

// uploadFake serves uploadAPI and keeps what each upload carried.
func uploadFake(t *testing.T) (*dsmfake.Fake, *[]dsmfake.Request) {
	t.Helper()

	var got []dsmfake.Request

	f := dsmfake.New(t)
	f.AddAPI(uploadAPI, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(_ *dsmfake.Fake, r dsmfake.Request) (any, int) {
			got = append(got, r)
			return map[string]any{"ok": true}, 0
		})

	return f, &got
}

var (
	uploadFilesFirst = client.Method{
		API: uploadAPI, Name: "import", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		FieldsAfterFiles: true, Checks: []client.Check{{Param: "desc", Is: client.IsName}},
	}
	uploadFieldsFirst = client.Method{
		API: uploadAPI, Name: "upload", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "desc", Is: client.IsName}},
	}
)

// Several named file parts go in the caller's order, with plain-text fields
// before them or, for a method marked FieldsAfterFiles, after them.
func TestUploadFiles(t *testing.T) {
	t.Parallel()

	f, got := uploadFake(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	files := []client.FilePart{
		{Field: "key", Name: "key.pem", Content: []byte("KEY")},
		{Field: "cert", Name: "cert.pem", Content: []byte("CERT")},
		{Field: "inter_cert", Name: "chain.pem", Content: []byte("CHAIN")},
	}
	p := client.Params{"desc": "tfacc-cert", "as_default": false, "id": "", "secret": client.NewSecret("s3")}

	var out struct {
		OK bool `json:"ok"`
	}

	if err := c.CallUploadFiles(ctx, uploadFilesFirst, p, files, &out); err != nil || !out.OK {
		t.Fatalf("files-first upload: %v, %+v", err, out)
	}

	if err := c.CallUploadFiles(ctx, uploadFieldsFirst, p, files, nil); err != nil {
		t.Fatalf("fields-first upload: %v", err)
	}

	if len(*got) != 2 {
		t.Fatalf("%d uploads arrived, want 2", len(*got))
	}

	first, second := (*got)[0], (*got)[1]

	if want := []string{"key", "cert", "inter_cert", "as_default", "desc", "id", "secret"}; !slices.Equal(first.Order, want) {
		t.Errorf("files-first parts %v, want %v", first.Order, want)
	}

	if want := []string{"as_default", "desc", "id", "secret", "key", "cert", "inter_cert"}; !slices.Equal(second.Order, want) {
		t.Errorf("fields-first parts %v, want %v", second.Order, want)
	}

	for i, file := range first.Files {
		if file.Field != files[i].Field || file.Name != files[i].Name || string(file.Content) != string(files[i].Content) {
			t.Errorf("file part %d is %s %s %q", i, file.Field, file.Name, file.Content)
		}
	}

	// Plain text, also for a Secret and a boolean.
	if first.Form.Get("desc") != "tfacc-cert" || first.Form.Get("as_default") != "false" || first.Form.Get("secret") != "s3" {
		t.Errorf("fields arrived as desc=%q as_default=%q secret=%q", first.Form.Get("desc"), first.Form.Get("as_default"), first.Form.Get("secret"))
	}
}

func TestUploadFilesRefusals(t *testing.T) {
	t.Parallel()

	f, got := uploadFake(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	one := func(field, name string) []client.FilePart {
		return []client.FilePart{{Field: field, Name: name, Content: []byte("x")}}
	}
	big := []client.FilePart{
		{Field: "a", Name: "a", Content: make([]byte, client.MaxTransferBytes)},
		{Field: "b", Name: "b", Content: []byte("x")},
	}

	cases := map[string]struct {
		m     client.Method
		p     client.Params
		files []client.FilePart
	}{
		"no file":              {uploadFieldsFirst, client.Params{"desc": "tfacc-a"}, nil},
		"reserved field":       {uploadFieldsFirst, client.Params{"desc": "tfacc-a"}, one("_sid", "a")},
		"empty field":          {uploadFieldsFirst, client.Params{"desc": "tfacc-a"}, one("", "a")},
		"field used twice":     {uploadFieldsFirst, client.Params{"desc": "tfacc-a"}, append(one("a", "a"), one("a", "b")...)},
		"field is a parameter": {uploadFieldsFirst, client.Params{"desc": "tfacc-a", "key": "x"}, one("key", "a")},
		"file name with path":  {uploadFieldsFirst, client.Params{"desc": "tfacc-a"}, one("key", "../a")},
		"too large in all":     {uploadFieldsFirst, client.Params{"desc": "tfacc-a"}, big},
		"guard":                {uploadFieldsFirst, client.Params{"desc": "production"}, one("key", "a")},
		"nested value":         {uploadFieldsFirst, client.Params{"desc": "tfacc-a", "x": []string{"a"}}, one("key", "a")},
		"a read":               {client.Method{API: uploadAPI, Name: "upload", Versions: []int{1}, Kind: client.KindRead}, client.Params{}, one("key", "a")},
	}

	for label, tc := range cases {
		if err := c.CallUploadFiles(ctx, tc.m, tc.p, tc.files, nil); err == nil {
			t.Errorf("%s: not refused", label)
		}
	}

	if len(*got) != 0 {
		t.Errorf("%d refused uploads arrived", len(*got))
	}
}

// ReloadAPIs makes the next call fetch DSM's API list again, so an API a
// package added in the same run becomes usable.
func TestReloadAPIs(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	m := client.Method{API: "SYNO.Test.Late", Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

	var unsupported *client.UnsupportedAPIError
	if err := c.Call(ctx, m, client.Params{}, nil); !errors.As(err, &unsupported) {
		t.Fatalf("before the API exists: %v", err)
	}

	f.AddAPI("SYNO.Test.Late", dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) { return nil, 0 })

	if err := c.Call(ctx, m, client.Params{}, nil); err == nil {
		t.Fatal("the cached API list already had the new API")
	}

	c.ReloadAPIs(ctx)

	if err := c.Call(ctx, m, client.Params{}, nil); err != nil {
		t.Fatalf("after ReloadAPIs: %v", err)
	}

	if n := f.Calls("SYNO.API.Info.query"); n != 2 {
		t.Errorf("the API list was fetched %d times, want 2", n)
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

			f.LoginCode = 117

			if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 117 {
				t.Fatalf("the busy sign-in answered %v, want code 117", err)
			}

			if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != sent {
				t.Fatalf("%d confirmations reached DSM, want %d", n, sent)
			}

			f.LoginCode = 0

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
		f.APIs["SYNO.API.Info"] = broken

		if _, err := c.ConfirmPassword(ctx); client.ErrorCode(err) != 104 {
			t.Fatalf("the failed API list answered %v, want code 104", err)
		}

		if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 0 {
			t.Fatalf("%d confirmations reached DSM, want 0", n)
		}

		f.APIs["SYNO.API.Info"] = info

		if _, err := c.ConfirmPassword(ctx); err != nil {
			t.Fatalf("the confirmation after an API list error failed: %v", err)
		}

		if n := f.Calls("SYNO.Core.User.PasswordConfirm.auth"); n != 1 {
			t.Errorf("%d confirmations reached DSM, want 1", n)
		}
	})
}

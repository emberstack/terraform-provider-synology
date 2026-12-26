package user_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// The client goes on with a password it gave its own account, for a sign-in
// and for a confirmation, once DSM acknowledged it.
func TestSetPasswordOfTheSignedInAccount(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Username = "tfacc-signed-in"
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1030, "description": "", "email": ""},
		map[string]any{"name": "tfacc-other", "uid": 1031, "description": "", "email": ""})
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	set := func(name, password string) error {
		return user.Set(ctx, c, name, user.Account{Password: client.NewSecret(password)})
	}

	// Signs in again: DSM ended the session.
	signIn := func(when string) {
		t.Helper()

		f.FailOnce("SYNO.Core.User.list", 119)

		if _, err := user.List(ctx, c); err != nil {
			t.Fatalf("signing in %s: %v", when, err)
		}
	}

	if err := set("tfacc-other", "theirs"); err != nil {
		t.Fatal(err)
	}

	signIn("after another account's password changed")

	f.FailOnce("SYNO.Core.User.set", 105)

	if err := set(f.Username, "refused"); client.ErrorCode(err) != 105 {
		t.Fatalf("a refused set answered %v", err)
	}

	signIn("after a refused password change")

	if err := set(f.Username, "rotated"); err != nil {
		t.Fatal(err)
	}

	signIn("after the account's own password changed")

	if _, err := c.ConfirmPassword(ctx); err != nil {
		t.Fatalf("confirming the new password: %v", err)
	}

	// Without a password, a set changes nothing the client holds.
	if err := user.Set(ctx, c, f.Username, user.Account{Description: "d"}); err != nil {
		t.Fatal(err)
	}

	signIn("after a set without a password")
}

func TestExpiryDate(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"2027/1/5":   "2027-01-05",
		"2031/12/31": "2031-12-31",
		"normal":     "",
		"now":        "",
		"2027-01-05": "",
		"2027/2/30":  "",
		"2027/1":     "",
		"x/1/5":      "",
	}

	for in, want := range cases {
		if got := user.ExpiryDate(in); got != want {
			t.Errorf("ExpiryDate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExpiredValue(t *testing.T) {
	t.Parallel()

	if got, err := user.ExpiredValue("2027-01-05"); err != nil || got != "2027/1/5" {
		t.Errorf("ExpiredValue = %q, %v", got, err)
	}

	if _, err := user.ExpiredValue("2027/1/5"); err == nil {
		t.Error("ExpiredValue accepted DSM's own form")
	}
}

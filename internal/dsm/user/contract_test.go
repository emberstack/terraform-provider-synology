package user_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.User answers the calls the provider makes,
// including the refusals it relies on. The password carries a quote and a
// backslash, which must travel as a JSON string; the resource acceptance test
// signs in to prove DSM stored it decoded.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	name, missing := dsmtest.Prefix+token+"-u", dsmtest.Prefix+token+"-missing"
	password := client.NewSecret(`"\` + acctest.Password(t))

	if err := user.Create(ctx, c, name, user.Account{Password: password, Description: "contract", Email: "contract@example.com"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	u, found, err := user.Find(ctx, c, name)
	if err != nil || !found || u.UID == nil || dsmtest.Str(u.Description) != "contract" || dsmtest.Str(u.Email) != "contract@example.com" {
		t.Fatalf("after create, find = %+v, %v, %v", u, found, err)
	}

	if err := user.Create(ctx, c, name, user.Account{Password: password}); client.ErrorCode(err) != user.CodeExists {
		t.Errorf("a duplicate create answered %v, want code %d", err, user.CodeExists)
	}

	if err := user.Set(ctx, c, name, user.Account{Description: "changed", Email: "contract@example.com"}); err != nil {
		t.Errorf("set: %v", err)
	}

	// A set without a key keeps that field.
	if err := c.Call(ctx, user.MethodSet, client.Params{"name": name, "description": "no email key"}, nil); err != nil {
		t.Errorf("set without email: %v", err)
	}

	if u, _, err := user.Find(ctx, c, name); err != nil || dsmtest.Str(u.Description) != "no email key" || dsmtest.Str(u.Email) != "contract@example.com" {
		t.Errorf("after a set without email, description = %s, email = %s, %v", dsmtest.Str(u.Description), dsmtest.Str(u.Email), err)
	}

	// A new password travels as a JSON string too.
	rotated := user.Account{Password: client.NewSecret(`\"` + acctest.Password(t)), Description: "no email key", Email: "contract@example.com"}
	if err := user.Set(ctx, c, name, rotated); err != nil {
		t.Errorf("set with a new password: %v", err)
	}

	if err := user.Set(ctx, c, missing, user.Account{}); client.ErrorCode(err) != user.CodeNotFound {
		t.Errorf("a set of a missing user answered %v, want code %d", err, user.CodeNotFound)
	}

	accountSettings(t, c, name, missing)

	if err := user.Delete(ctx, c, missing); client.ErrorCode(err) != user.CodeDeleteNotFound {
		t.Errorf("a delete of a missing user answered %v, want code %d", err, user.CodeDeleteNotFound)
	}

	if err := user.Delete(ctx, c, name); err != nil {
		t.Errorf("delete: %v", err)
	}

	if _, found, err := user.Find(ctx, c, name); err != nil || found {
		t.Errorf("after delete, found = %v, %v", found, err)
	}

	// Confirming the signed-in account's password changes nothing and
	// answers a token for the next write.
	if token, err := c.ConfirmPassword(ctx); err != nil || token.IsZero() {
		t.Errorf("password confirmation: %v", err)
	}
}

func TestUserContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	// SYNO.Core.User.PasswordPolicy and .UsernamePolicy belong to the
	// accountpolicy contract.
	dsmtest.CheckShapes(t, recordings, "SYNO.Core.User.list.", "SYNO.Core.User.get.", "SYNO.Core.User.create.", "SYNO.Core.User.set.",
		"SYNO.Core.User.delete.", "SYNO.Core.User.PasswordConfirm.", "SYNO.Core.User.PasswordExpiry.")
}

func TestAccUserContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users)

	contract(t, c, token)
}

// accountSettings is how DSM stores and reports the account settings: expired,
// cannot_chg_passwd and passwd_never_expire.
func accountSettings(t *testing.T, c *client.Client, name, missing string) {
	t.Helper()

	ctx := context.Background()
	str := func(s string) *string { return &s }
	yes, no := true, false

	// set changes only the account settings; description and email stay as the
	// caller left them.
	set := func(s user.AccountSettings) error {
		return user.Set(ctx, c, name, user.Account{Description: "no email key", Email: "contract@example.com", Settings: s})
	}

	detail := func() user.Detail {
		t.Helper()

		d, err := user.Get(ctx, c, name)
		if err != nil {
			t.Fatalf("get: %v", err)
		}

		return d
	}

	if d := detail(); dsmtest.Str(d.Expired) != user.ExpiredNormal || d.CannotChangePassword == nil || *d.CannotChangePassword ||
		d.PasswordNeverExpires == nil || d.PasswordLastChange == nil || d.PasswordPending == nil || len(d.MemberOf) == 0 {
		t.Errorf("get after create = %+v", d)
	}

	if err := set(user.AccountSettings{Expired: str(user.ExpiredDisabled), CannotChangePassword: &yes}); err != nil {
		t.Errorf("set disabled: %v", err)
	}

	if d := detail(); dsmtest.Str(d.Expired) != user.ExpiredDisabled || !dsmtest.True(d.CannotChangePassword) {
		t.Errorf("after disabling, expired = %s, cannot_chg_passwd = %v", dsmtest.Str(d.Expired), d.CannotChangePassword)
	}

	// A date is written and read as Y/n/j, without leading zeros.
	date, err := user.ExpiredValue("2031-01-05")
	if err != nil || date != "2031/1/5" {
		t.Fatalf("ExpiredValue = %q, %v", date, err)
	}

	if err := set(user.AccountSettings{Expired: &date, CannotChangePassword: &no}); err != nil {
		t.Errorf("set an expiry date: %v", err)
	}

	if d := detail(); dsmtest.Str(d.Expired) != "2031/1/5" || user.ExpiryDate(*d.Expired) != "2031-01-05" || dsmtest.True(d.CannotChangePassword) {
		t.Errorf("after an expiry date, expired = %s", dsmtest.Str(d.Expired))
	}

	// DSM answers success to a date it cannot read and keeps the old value.
	if err := set(user.AccountSettings{Expired: str("2032-01-05")}); err != nil {
		t.Errorf("set an unreadable date: %v", err)
	}

	if d := detail(); dsmtest.Str(d.Expired) != "2031/1/5" {
		t.Errorf("after an unreadable date, expired = %s", dsmtest.Str(d.Expired))
	}

	// While password expiry is off, DSM keeps passwd_never_expire true.
	expiry, err := user.PasswordExpiryEnabled(ctx, c)
	if err != nil {
		t.Fatalf("password expiry: %v", err)
	}

	if err := set(user.AccountSettings{Expired: str(user.ExpiredNormal), PasswordNeverExpires: &no}); err != nil {
		t.Errorf("set passwd_never_expire false: %v", err)
	}

	if d := detail(); dsmtest.Str(d.Expired) != user.ExpiredNormal || (!expiry && !dsmtest.True(d.PasswordNeverExpires)) {
		t.Errorf("with password expiry %v, after passwd_never_expire false: expired = %s, passwd_never_expire = %v", expiry, dsmtest.Str(d.Expired), d.PasswordNeverExpires)
	}

	users, err := user.List(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	for _, u := range users {
		if dsmtest.Str(u.Name) == name && (u.PasswordNeverExpires == nil || u.TwoFactor == nil || dsmtest.Str(u.Expired) != user.ExpiredNormal) {
			t.Errorf("list = %+v", u)
		}
	}

	// get answers 3106 for a missing name, and for keys only list offers.
	if _, err := user.Get(ctx, c, missing); client.ErrorCode(err) != user.CodeNotFound {
		t.Errorf("a get of a missing user answered %v, want code %d", err, user.CodeNotFound)
	}

	var reply map[string]any
	if err := c.Call(ctx, user.MethodGet, client.Params{"name": name, "additional": []string{"uid"}}, &reply); client.ErrorCode(err) != user.CodeNotFound {
		t.Errorf("a get asking for uid answered %v, want code %d", err, user.CodeNotFound)
	}

	// create takes the account settings too.
	other := name + "-flags"
	disabled := user.Account{
		Password: client.NewSecret(acctest.Password(t)),
		Settings: user.AccountSettings{Expired: str(user.ExpiredDisabled), CannotChangePassword: &yes},
	}

	if err := user.Create(ctx, c, other, disabled); err != nil {
		t.Fatalf("create with settings: %v", err)
	}

	if d, err := user.Get(ctx, c, other); err != nil || dsmtest.Str(d.Expired) != user.ExpiredDisabled || !dsmtest.True(d.CannotChangePassword) {
		t.Errorf("after a create with settings, get = %+v, %v", d, err)
	}

	if err := user.Delete(ctx, c, other); err != nil {
		t.Errorf("delete: %v", err)
	}
}

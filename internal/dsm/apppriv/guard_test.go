package apppriv_test

import (
	"context"
	"errors"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// guardedClient returns a client for f with the write guard on and this write
// allow-list.
func guardedClient(t *testing.T, f *dsmfake.Fake, allow map[string][]string) *client.Client {
	t.Helper()

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		WritePrefix:        dsmtest.Prefix,
		WriteAllow:         allow,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close(context.Background()) })

	return c
}

// TestEveryoneWriteGuard checks that the write guard admits only the everyone
// rule of an application on the allow-list, and that the allow-list admits no
// other principal's rule and no delete.
func TestEveryoneWriteGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	ctx := context.Background()

	without := guardedClient(t, f, nil)
	allowed := guardedClient(t, f, map[string][]string{apppriv.AllowClass: {app}})

	deny := []string{apppriv.AnyAddress}
	everyone := apppriv.Rule{Type: apppriv.TypeEveryone, Name: apppriv.TypeEveryone, AppID: app, DenyIP: deny}

	for _, tc := range []struct {
		what string
		send func() error
	}{
		{"the everyone rule without the allow-list", func() error {
			return apppriv.SetEveryone(ctx, without, app, nil, deny)
		}},
		{"the everyone rule of another application", func() error {
			return apppriv.SetEveryone(ctx, allowed, "SYNO.Desktop", nil, deny)
		}},
		{"the everyone rule among the rules of users and groups", func() error {
			return apppriv.SetRules(ctx, allowed, []apppriv.Rule{everyone})
		}},
		{"a user without the prefix, on an allowed application", func() error {
			return apppriv.SetRules(ctx, allowed, []apppriv.Rule{{Type: apppriv.TypeUser, Name: "admin", AppID: app, DenyIP: deny}})
		}},
		{"deleting the everyone rule", func() error {
			return apppriv.DeleteRules(ctx, allowed, []apppriv.Rule{everyone})
		}},
	} {
		err := tc.send()

		var refused *client.RequestError
		if !errors.As(err, &refused) || client.OutcomeUnknown(err) {
			t.Errorf("%s: %v; want a refusal before sending", tc.what, err)
		}
	}

	if set, del := f.Calls("SYNO.Core.AppPriv.Rule.set"), f.Calls("SYNO.Core.AppPriv.Rule.delete"); set != 0 || del != 0 {
		t.Fatalf("%d sets and %d deletes reached DSM, want none", set, del)
	}

	if err := apppriv.SetEveryone(ctx, allowed, app, nil, deny); err != nil {
		t.Fatalf("the everyone rule of an allowed application: %v", err)
	}

	if got := f.AppRule(app, apppriv.TypeEveryone, apppriv.TypeEveryone); got != "allow=;deny=0.0.0.0" {
		t.Errorf("the everyone rule is %q after the set", got)
	}

	if got := f.AppRule("SYNO.Desktop", apppriv.TypeEveryone, apppriv.TypeEveryone); got != "allow=0.0.0.0;deny=" {
		t.Errorf("the everyone rule of the other application is %q, want the one it had", got)
	}
}

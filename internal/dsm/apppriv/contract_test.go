package apppriv_test

import (
	"context"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// app is the application the contract writes rules for: FTP, whose service is
// off on the test DSM and whose only rule there is the default.
const app = "SYNO.FTP"

// contract is how SYNO.Core.AppPriv answers the calls the provider makes,
// including the refusals it relies on. It never touches the everyone rule:
// TestAccAppPrivilegesEveryone, of the resource, writes that one.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	u, g, missing := dsmtest.Prefix+token+"-u", dsmtest.Prefix+token+"-g", dsmtest.Prefix+token+"-missing"

	apps, err := apppriv.Apps(ctx, c)
	if err != nil || !slices.ContainsFunc(apps, func(a apppriv.App) bool { return a.ID == app && a.Local && a.SupportIP }) {
		t.Fatalf("apps = %+v, %v; want %s for local accounts, with addresses", apps, err, app)
	}

	if err := user.Create(ctx, c, u, user.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	if err := group.Create(ctx, c, g, ""); err != nil {
		t.Fatalf("create group: %v", err)
	}

	find := func(typ, name string) (apppriv.Rule, bool) {
		t.Helper()

		rules, err := apppriv.Rules(ctx, c, app)
		if err != nil {
			t.Fatalf("rules: %v", err)
		}

		for _, r := range rules {
			if r.Type == typ && r.Name == name {
				return r, true
			}
		}

		return apppriv.Rule{}, false
	}

	allow := apppriv.Rule{Type: apppriv.TypeUser, Name: u, AppID: app, AllowIP: []string{apppriv.AnyAddress}}
	deny := apppriv.Rule{Type: apppriv.TypeGroup, Name: g, AppID: app, DenyIP: []string{apppriv.AnyAddress}}

	if err := apppriv.SetRules(ctx, c, []apppriv.Rule{allow, deny}); err != nil {
		t.Errorf("set: %v", err)
	}

	if r, ok := find(apppriv.TypeUser, u); !ok || r.Access() != "allow" {
		t.Errorf("after set, the user's rule = %+v, %v", r, ok)
	}

	if r, ok := find(apppriv.TypeGroup, g); !ok || r.Access() != "deny" {
		t.Errorf("after set, the group's rule = %+v, %v", r, ok)
	}

	if _, ok := find(apppriv.TypeEveryone, apppriv.TypeEveryone); !ok {
		t.Error("the default rule is gone")
	}

	// set merges: the group's rule stays.
	custom := apppriv.Rule{Type: apppriv.TypeUser, Name: u, AppID: app, AllowIP: []string{"192.0.2.0/255.255.255.0"}, DenyIP: []string{"198.51.100.7"}}
	if err := apppriv.SetRules(ctx, c, []apppriv.Rule{custom}); err != nil {
		t.Errorf("set custom: %v", err)
	}

	if r, ok := find(apppriv.TypeUser, u); !ok || r.Access() != "custom" || !slices.Equal(r.AllowIP, custom.AllowIP) || !slices.Equal(r.DenyIP, custom.DenyIP) {
		t.Errorf("after a custom rule, the user's rule = %+v, %v", r, ok)
	}

	if _, ok := find(apppriv.TypeGroup, g); !ok {
		t.Error("a set for the user removed the group's rule")
	}

	if err := apppriv.DeleteRules(ctx, c, []apppriv.Rule{deny}); err != nil {
		t.Errorf("delete: %v", err)
	}

	if _, ok := find(apppriv.TypeGroup, g); ok {
		t.Error("the group's rule is still there after delete")
	}

	if err := apppriv.SetRules(ctx, c, []apppriv.Rule{{Type: apppriv.TypeUser, Name: missing, AppID: app, AllowIP: []string{apppriv.AnyAddress}}}); client.ErrorCode(err) != apppriv.CodeUnknownPrincipal {
		t.Errorf("a set for a missing user answered %v, want code %d", err, apppriv.CodeUnknownPrincipal)
	}

	if err := apppriv.SetRules(ctx, c, []apppriv.Rule{{Type: apppriv.TypeUser, Name: u, AppID: app}}); client.ErrorCode(err) != apppriv.CodeNoAddress {
		t.Errorf("a rule without addresses answered %v, want code %d", err, apppriv.CodeNoAddress)
	}

	// DSM drops a principal's rules with the principal.
	if err := user.Delete(ctx, c, u); err != nil {
		t.Errorf("delete user: %v", err)
	}

	if _, ok := find(apppriv.TypeUser, u); ok {
		t.Error("the deleted user's rule is still listed")
	}

	if err := group.Delete(ctx, c, g); err != nil {
		t.Errorf("delete group: %v", err)
	}
}

func TestAppPrivContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.AppPriv.")
}

func TestAccAppPrivContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users, acctest.Groups)

	contract(t, c, token)
}

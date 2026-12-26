package quota_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.Quota answers the calls the provider makes, on a
// user, a group and two shared folders of its own.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	name := dsmtest.Prefix + token
	usr, grp, first, second := name+"-u", name+"-g", name+"-a", name+"-b"

	for _, s := range []string{first, second} {
		if err := share.Create(ctx, c, s, share.Settings{Volume: volume, RecycleBin: true}); err != nil {
			t.Fatalf("create shared folder: %v", err)
		}
	}

	if err := user.Create(ctx, c, usr, user.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	if err := group.Create(ctx, c, grp, ""); err != nil {
		t.Fatalf("create group: %v", err)
	}

	limit := func(kind quota.Kind, principal, folder string) int64 {
		t.Helper()

		row, found, err := quota.Find(ctx, c, kind, principal, folder)
		if err != nil || !found {
			t.Fatalf("%s %s on %s: found %v, %v", kind, principal, folder, found, err)
		}

		if row.Volume == nil || *row.Volume != volume || row.QuotaStatus == nil {
			t.Errorf("%s %s on %s: volume %v, status %v", kind, principal, folder, row.Volume, row.QuotaStatus)
		}

		if kind == quota.User && (row.GroupLimitMB == nil || row.UsedMB == nil) {
			t.Errorf("a user's row lacks group_limit or used: %+v", row)
		}

		return *row.LimitMB
	}

	// A new principal has no quota anywhere.
	if got := limit(quota.User, usr, first); got != 0 {
		t.Errorf("a new user's quota is %d", got)
	}

	// set merges: each write names one shared folder and keeps the others.
	for _, k := range []struct {
		kind      quota.Kind
		principal string
	}{{quota.User, usr}, {quota.Group, grp}} {
		if err := quota.Set(ctx, c, k.kind, k.principal, first, 1024); err != nil {
			t.Fatalf("set %s quota: %v", k.kind, err)
		}

		if err := quota.Set(ctx, c, k.kind, k.principal, second, 512); err != nil {
			t.Fatalf("set %s quota: %v", k.kind, err)
		}

		if a, b := limit(k.kind, k.principal, first), limit(k.kind, k.principal, second); a != 1024 || b != 512 {
			t.Errorf("%s quotas %d and %d, want 1024 and 512", k.kind, a, b)
		}

		if err := quota.Set(ctx, c, k.kind, k.principal, first, 0); err != nil {
			t.Errorf("remove %s quota: %v", k.kind, err)
		}

		if a, b := limit(k.kind, k.principal, first), limit(k.kind, k.principal, second); a != 0 || b != 512 {
			t.Errorf("after removing one, %s quotas %d and %d, want 0 and 512", k.kind, a, b)
		}
	}

	for _, k := range []quota.Kind{quota.User, quota.Group} {
		if _, err := quota.Get(ctx, c, k, name+"-nobody"); client.ErrorCode(err) != quota.CodeNotFound {
			t.Errorf("a %s quota read for a missing principal answered %v, want code %d", k, err, quota.CodeNotFound)
		}
	}

	if err := quota.Set(ctx, c, quota.User, name+"-nobody", first, 10); client.ErrorCode(err) != quota.CodeNotFound {
		t.Errorf("a quota set for a missing user answered %v, want code %d", err, quota.CodeNotFound)
	}

	if err := quota.Set(ctx, c, quota.User, usr, name+"-missing", 10); client.ErrorCode(err) != quota.CodeNotFound {
		t.Errorf("a quota set on a missing shared folder answered %v, want code %d", err, quota.CodeNotFound)
	}

	if err := user.Delete(ctx, c, usr); err != nil {
		t.Errorf("delete user: %v", err)
	}

	if err := group.Delete(ctx, c, grp); err != nil {
		t.Errorf("delete group: %v", err)
	}

	for _, s := range []string{first, second} {
		if err := share.Delete(ctx, c, s); err != nil {
			t.Errorf("delete shared folder: %v", err)
		}
	}
}

func TestQuotaContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Quota.")
}

func TestAccQuotaContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares, acctest.Users, acctest.Groups)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

// TestSetSerialisesOnePrincipal: sets for one user on two shared folders,
// sent at once, reach DSM one after the other; DSM merges each into the
// user's rows.
func TestSetSerialisesOnePrincipal(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	usr := dsmtest.Prefix + "u"
	f.Users = append(f.Users, map[string]any{"name": usr, "uid": 1030})
	f.Shares = []map[string]any{
		{"name": dsmtest.Prefix + "a", "vol_path": "/volume1", "uuid": "u-a"},
		{"name": dsmtest.Prefix + "b", "vol_path": "/volume1", "uuid": "u-b"},
	}
	f.SlowQuotaSets(300 * time.Millisecond)

	c, _ := dsmtest.FakeClient(t, f)

	var wg sync.WaitGroup

	for _, s := range []string{dsmtest.Prefix + "a", dsmtest.Prefix + "b"} {
		wg.Go(func() {
			if err := quota.Set(context.Background(), c, quota.User, usr, s, 100); err != nil {
				t.Errorf("set %s: %v", s, err)
			}
		})
	}

	wg.Wait()

	if n := f.QuotaSetOverlap(usr); n != 1 {
		t.Errorf("%d sets for one user were in flight at once, want 1", n)
	}

	for _, s := range []string{dsmtest.Prefix + "a", dsmtest.Prefix + "b"} {
		if got := f.Quota("user", usr, s); got != 100 {
			t.Errorf("quota on %s = %d, want 100", s, got)
		}
	}
}

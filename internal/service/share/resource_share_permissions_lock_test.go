package share_test

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestMain points the user cache directory, where permission writes keep
// their lock files, at a temporary directory, so tests leave nothing behind.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "share-locks-")
	if err != nil {
		panic(err)
	}

	// The variable os.UserCacheDir reads on each system. On macOS that is
	// HOME, which Terraform needs, so lock files there stay in the real
	// cache directory.
	switch runtime.GOOS {
	case "windows":
		_ = os.Setenv("LocalAppData", dir)
	case "darwin", "ios", "plan9":
	default:
		_ = os.Setenv("XDG_CACHE_HOME", dir)
	}

	code := m.Run()

	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// TestSharePermissionsWaitForLock: while another handle holds the lock on a
// shared folder's permissions, as another Terraform run's provider would, it
// waits and writes nothing; once the lock is released, the apply goes on. The
// lock is held from PreConfig for 10 s, well past terraform init and plan, so
// a provider that does not wait writes while it is held.
func TestSharePermissionsWaitForLock(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	// The lock file is keyed by the endpoint and the shared folder; this
	// client exists only to name it.
	c, err := client.New(client.Config{Endpoint: f.URL()})
	if err != nil {
		t.Fatal(err)
	}

	var writesWhileHeld atomic.Int64
	writesWhileHeld.Store(-1)

	holdLock := func() {
		unlock, err := dsm.LockFile(context.Background(), dsm.LockPath(c, "SYNO.Core.Share.Permission/tfacc-s"), "the test lock")
		if err != nil {
			t.Fatal(err)
		}

		go func() {
			time.Sleep(10 * time.Second)
			writesWhileHeld.Store(int64(len(f.PermissionWrites())))
			unlock()
		}()
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: holdLock,
			Config:    sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`),
			Check: resource.ComposeAggregateTestCheckFunc(
				sharePermissionIs(f, "local_user", "tfacc-u1", "read_only"),
				func(*terraform.State) error {
					if n := writesWhileHeld.Load(); n != 0 {
						return fmt.Errorf("%d permission writes while the lock was held elsewhere (-1: not released yet)", n)
					}

					return nil
				},
			),
		}},
	})
}

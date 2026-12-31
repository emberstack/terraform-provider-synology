package share_test

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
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

// applyCounter wraps a provider's server and counts the applies that reach it.
type applyCounter struct {
	tfprotov6.ProviderServer

	applies *atomic.Int64
}

func (s applyCounter) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	s.applies.Add(1)

	return s.ProviderServer.ApplyResourceChange(ctx, req)
}

// TestSharePermissionsWaitForLock: while another handle holds the lock on a
// shared folder's permissions, as another Terraform run's provider would, the
// provider waits and writes nothing; once the lock is released, the apply goes
// on. The lock is taken between the plan and the apply. The provider takes it
// before it calls DSM, so nothing DSM sees can tell that the apply is running:
// the apply reaching the provider's server does, and the lock is held for a
// second more, in which a provider that does not wait would write.
func TestSharePermissionsWaitForLock(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	var applies atomic.Int64

	factories := acctest.FakeFactories(f)
	for name, start := range factories {
		factories[name] = func() (tfprotov6.ProviderServer, error) {
			srv, err := start()
			if err != nil {
				return nil, err
			}

			return applyCounter{ProviderServer: srv, applies: &applies}, nil
		}
	}

	// The lock file is keyed by the endpoint and the shared folder; this
	// client exists only to name it.
	c, err := client.New(client.Config{Endpoint: f.URL()})
	if err != nil {
		t.Fatal(err)
	}

	var writesWhileHeld atomic.Int64
	writesWhileHeld.Store(-1)

	holdLock := func() {
		unlock, err := dsm.LockFile(context.Background(), dsm.LockPath(c, dsmshare.PermissionsLockKey("tfacc-s")), "the test lock")
		if err != nil {
			t.Fatal(err)
		}

		go func() {
			defer unlock()

			for deadline := time.Now().Add(time.Minute); applies.Load() == 0; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					return
				}
			}

			time.Sleep(time.Second)
			writesWhileHeld.Store(int64(len(f.PermissionWrites())))
		}()
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config:           sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(holdLock)}},
			Check: resource.ComposeAggregateTestCheckFunc(
				sharePermissionIs(f, "local_user", "tfacc-u1", "read_only"),
				func(*terraform.State) error {
					if n := writesWhileHeld.Load(); n != 0 {
						return fmt.Errorf("%d permission writes while the lock was held elsewhere (-1: the apply never reached the provider)", n)
					}

					return nil
				},
			),
		}},
	})
}

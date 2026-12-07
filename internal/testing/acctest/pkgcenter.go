package acctest

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// TestPackage is the package write tests install, run and uninstall: PDF
// Viewer is small, has no dependencies, opens no port and has no licence
// agreement.
const TestPackage = "PDFViewer"

// packageSweepBudget bounds how long a sweep waits for DSM to uninstall a
// test package.
const packageSweepBudget = 5 * time.Minute

// PackageAllowed reports whether SYNOLOGY_ACC_WRITE_ALLOW lets tests write
// the package id.
func PackageAllowed(id string) bool {
	for _, class := range strings.Split(os.Getenv(provider.EnvAccWriteAllow), ";") {
		name, list, ok := strings.Cut(strings.TrimSpace(class), "=")
		if ok && strings.TrimSpace(name) == dsmpkgcenter.AllowClass {
			for _, entry := range strings.Split(list, ",") {
				if strings.TrimSpace(entry) == id {
					return true
				}
			}
		}
	}

	return false
}

// SetupPackage prepares a test that installs the package id, after Setup: it
// skips the test unless the write allow-list names the package and none of
// the packages it conflicts with is installed, and uninstalls the package
// before the test, when an interrupted run left it, and after the test,
// whatever its outcome.
func SetupPackage(t *testing.T, c *client.Client, id string, conflicts ...string) {
	t.Helper()

	if !PackageAllowed(id) {
		t.Skipf("%s does not list %s=%s; package write tests are opt-in", provider.EnvAccWriteAllow, dsmpkgcenter.AllowClass, id)
	}

	installed, err := dsmpkgcenter.List(context.Background(), c)
	if err != nil {
		t.Fatalf("listing packages: %v", err)
	}

	for _, p := range installed {
		if slices.Contains(conflicts, p.ID) {
			t.Skipf("package %s is installed and conflicts with %s", p.ID, id)
		}
	}

	if err := sweepPackage(t, c, id); err != nil {
		t.Fatalf("sweep before the test: %v", err)
	}

	t.Cleanup(func() {
		if err := sweepPackage(t, c, id); err != nil {
			t.Errorf("sweep after the test: %v", err)
		}
	})
}

// sweepPackage uninstalls the package id when it is installed, and waits
// until DSM no longer lists it.
func sweepPackage(t *testing.T, c *client.Client, id string) error {
	t.Helper()

	ctx := context.Background()

	var p dsmpkgcenter.Package

	// Wait out an install or uninstall still running.
	settled, err := kit.Converge(ctx, packageSweepBudget, func(ctx context.Context) (bool, error) {
		q, found, err := dsmpkgcenter.Find(ctx, c, id)
		if err != nil || !found {
			return err == nil, err
		}

		p = q

		return !q.Busy(), nil
	})
	switch {
	case err != nil:
		return err
	case !settled:
		return kit.Problemf("package %s stays busy; let Package Center finish, then uninstall it by hand", id)
	case p.ID == "":
		return nil
	}

	writeErr := dsmpkgcenter.Uninstall(ctx, c, p)

	gone, err := kit.Converge(ctx, packageSweepBudget, func(ctx context.Context) (bool, error) {
		_, found, err := dsmpkgcenter.Find(ctx, c, id)
		return !found, err
	})
	if err != nil || !gone {
		t.Logf("sweep: package %s is still installed (uninstall: %v, read: %v)", id, writeErr, err)
		return kit.Problemf("could not uninstall package %s; uninstall it by hand in Package Center", id)
	}

	c.ReloadAPIs(ctx)
	t.Logf("sweep: uninstalled leftover package %s", id)

	return nil
}

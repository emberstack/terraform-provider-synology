//go:build unix

package dsm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestTempLockDirMustBeOwn: a lock directory in the temporary directory that
// others can write to, or that is a link, is not used, and nothing is created
// where the link points.
func TestTempLockDirMustBeOwn(t *testing.T) {
	target := t.TempDir()

	for name, plant := range map[string]func(top string) error{
		"writable by others": func(top string) error {
			if err := os.Mkdir(top, 0o700); err != nil {
				return err
			}

			return os.Chmod(top, 0o777) //nolint:gosec // The mode the lock must refuse.
		},
		"a link": func(top string) error { return os.Symlink(target, top) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())

			if err := plant(filepath.Dir(tempLockDir())); err != nil {
				t.Fatal(err)
			}

			_, err := LockFile(context.Background(), filepath.Join(tempLockDir(), "x.lock"), "the test lock")

			var lockErr *LockError
			if !errors.As(err, &lockErr) || !lockErr.unusable {
				t.Errorf("error = %v, want the directory refused", err)
			}

			if planted, err := os.ReadDir(target); err != nil || len(planted) != 0 {
				t.Errorf("the link's target holds %v, %v; want nothing created through the link", planted, err)
			}
		})
	}
}

//go:build windows

package dsm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// TestLockDoesNotFallBackOnSharingViolation: a lock file another program has
// open without sharing cannot be opened for now. That error may pass, and may
// come while another process holds the lock file, so the lock is not taken on
// the fallback file, where it would not exclude that process.
func TestLockDoesNotFallBackOnSharingViolation(t *testing.T) {
	t.Parallel()

	path, fallback := filepath.Join(t.TempDir(), "x.lock"), filepath.Join(t.TempDir(), "x.lock")

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}

	// Share mode 0: no other handle may open the file while this one is open.
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	_, err = lockFileOrFallback(context.Background(), path, fallback, "the test lock")

	var lockErr *LockError
	if !errors.As(err, &lockErr) || lockErr.Path != path {
		t.Errorf("a lock file in use answered %v, want an error on %s", err, path)
	}

	if _, err := os.Stat(fallback); !os.IsNotExist(err) {
		t.Errorf("the fallback lock file was created: %v", err)
	}
}

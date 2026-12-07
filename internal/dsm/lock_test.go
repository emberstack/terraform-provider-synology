package dsm_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// TestMain points the user cache directory, where SerializeAcross keeps its
// lock files, at a temporary directory, so tests leave nothing behind.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dsm-locks-")
	if err != nil {
		panic(err)
	}

	// The variable os.UserCacheDir reads on each system.
	switch runtime.GOOS {
	case "windows":
		_ = os.Setenv("LocalAppData", dir)
	case "darwin", "ios", "plan9":
		_ = os.Setenv("HOME", dir)
	default:
		_ = os.Setenv("XDG_CACHE_HOME", dir)
	}

	code := m.Run()

	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// lockHelperEnv makes the test binary, started by a test, hold a lock as
// another process would; see TestLockHelperProcess.
const lockHelperEnv = "DSM_LOCK_HELPER_PATH"

func lockFileOrFail(t *testing.T, ctx context.Context, path string) func() {
	t.Helper()

	unlock, err := dsm.LockFile(ctx, path, "the test lock")
	if err != nil {
		t.Fatalf("LockFile: %v", err)
	}

	return unlock
}

// held reports whether path is locked: another handle cannot take it within
// a short wait. A lock it does take is released at once.
func held(t *testing.T, path string) bool {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	unlock, err := dsm.LockFile(ctx, path, "the test lock")
	if err == nil {
		unlock()
		return false
	}

	var lockErr *dsm.LockError
	if !errors.As(err, &lockErr) || !strings.Contains(err.Error(), "gave up waiting") {
		t.Fatalf("LockFile while held: %v, want a LockError that gave up waiting", err)
	}

	return true
}

// TestLockFileContends: two independent handles on one lock file exclude each
// other, a waiter gets the lock once it is released, and unlock may be called
// twice.
func TestLockFileContends(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "sub", "x.lock")
	first := lockFileOrFail(t, context.Background(), path)

	if !held(t, path) {
		t.Fatal("a second handle took a lock the first holds")
	}

	var got atomic.Bool

	done := make(chan func())

	go func() {
		unlock, err := dsm.LockFile(context.Background(), path, "the test lock")
		if err != nil {
			t.Errorf("waiting LockFile: %v", err)
			close(done)

			return
		}

		got.Store(true)
		done <- unlock
	}()

	time.Sleep(200 * time.Millisecond)

	if got.Load() {
		t.Fatal("the waiter took the lock while the first handle held it")
	}

	first()
	first()

	select {
	case second := <-done:
		if second == nil {
			return
		}

		if !held(t, path) {
			t.Error("the waiter's lock is not held")
		}

		second()
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter did not get the lock after it was released")
	}

	if held(t, path) {
		t.Error("the lock is still held after both handles released it")
	}

	if _, err := os.Stat(path); err != nil {
		t.Errorf("the lock file is gone: %v", err)
	}
}

// TestLockFileCancelled: a wait that ends with its context holds nothing, and
// its error is safe to show.
func TestLockFileCancelled(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "x.lock")
	unlock := lockFileOrFail(t, context.Background(), path)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := dsm.LockFile(ctx, path, `the permissions of shared folder "tfacc-s"`)
	if err == nil || !client.IsSafe(err) || !strings.Contains(err.Error(), `gave up waiting for another Terraform run to release the permissions of shared folder "tfacc-s"`) {
		t.Fatalf("error = %v, want a safe LockError naming what it waited for", err)
	}

	unlock()

	if held(t, path) {
		t.Error("a cancelled wait left the lock held")
	}
}

func TestLockFileUnusableDirectory(t *testing.T) {
	t.Parallel()

	// A file where the lock directory should be.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := dsm.LockFile(context.Background(), filepath.Join(blocker, "x.lock"), "the test lock")

	var lockErr *dsm.LockError
	if !errors.As(err, &lockErr) || !client.IsSafe(err) {
		t.Fatalf("error = %v, want a safe LockError", err)
	}
}

// TestLockFileAcrossProcesses: a lock another process holds keeps this one
// waiting, and the kernel releases it when that process exits, without an
// unlock.
func TestLockFileAcrossProcesses(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "x.lock")

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLockHelperProcess$") //nolint:gosec // The test binary itself.
	cmd.Env = append(os.Environ(), lockHelperEnv+"="+path)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("the helper process answered %q, %v", line, err)
	}

	if !held(t, path) {
		t.Fatal("this process took a lock another process holds")
	}

	// The helper exits when its stdin closes, without unlocking.
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper process: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	lockFileOrFail(t, ctx, path)()
}

// TestLockHelperProcess holds the lock file named in lockHelperEnv until its
// stdin closes, then exits without unlocking. It runs only as the helper
// process of TestLockFileAcrossProcesses.
func TestLockHelperProcess(t *testing.T) {
	path := os.Getenv(lockHelperEnv)
	if path == "" {
		t.Skip("runs only as a helper process")
	}

	if _, err := dsm.LockFile(context.Background(), path, "the test lock"); err != nil {
		t.Fatalf("helper LockFile: %v", err)
	}

	_, _ = os.Stdout.WriteString("locked\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func newClient(t *testing.T, endpoint string) *client.Client {
	t.Helper()

	c, err := client.New(client.Config{Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// TestSerializeAcross: two clients of one endpoint, whose in-process locks
// are separate, still exclude each other through the file lock, keyed by the
// endpoint and the key, without case.
func TestSerializeAcross(t *testing.T) {
	t.Parallel()

	a := newClient(t, "https://nas.example.com:5001")
	b := newClient(t, "https://NAS.example.com:5001/")
	other := newClient(t, "https://nas2.example.com:5001")

	path := dsm.LockPath(a, "SYNO.Core.Share.Permission/tfacc-s")
	if dsm.LockPath(b, "SYNO.Core.Share.Permission/TFACC-S") != path {
		t.Error("two spellings of one endpoint and key lock different files")
	}

	if dsm.LockPath(other, "SYNO.Core.Share.Permission/tfacc-s") == path || dsm.LockPath(a, "SYNO.Core.Share.Permission/tfacc-t") == path {
		t.Error("another endpoint or key locks the same file")
	}

	if filepath.Dir(path) != dsm.LockDir() || strings.Contains(path, "nas.example.com") || strings.Contains(path, "tfacc-s") {
		t.Errorf("lock path %s is not a hash in %s", path, dsm.LockDir())
	}

	unlock, err := dsm.SerializeAcross(context.Background(), a, "SYNO.Core.Share.Permission/tfacc-s", "the test lock")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	if _, err := dsm.SerializeAcross(ctx, b, "SYNO.Core.Share.Permission/tfacc-s", "the test lock"); err == nil {
		t.Fatal("another client of the same endpoint took a held lock")
	}

	// A different key is independent.
	unlockOther, err := dsm.SerializeAcross(context.Background(), a, "SYNO.Core.Share.Permission/tfacc-t", "the test lock")
	if err != nil {
		t.Fatal(err)
	}

	unlockOther()
	unlock()
	unlock()

	// Both locks are free again: the in-process one too, or this would
	// block.
	again, err := dsm.SerializeAcross(context.Background(), a, "SYNO.Core.Share.Permission/tfacc-s", "the test lock")
	if err != nil {
		t.Fatal(err)
	}

	again()
}

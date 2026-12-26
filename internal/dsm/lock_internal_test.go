package dsm

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// TestLockFallsBackFromUnusableDirectory: a lock whose directory cannot be
// created is taken on the fallback file, and two holders that both fall back
// exclude each other there.
func TestLockFallsBackFromUnusableDirectory(t *testing.T) {
	t.Parallel()

	// A file where the lock directory should be.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	path, fallback := filepath.Join(blocker, "locks", "x.lock"), filepath.Join(t.TempDir(), "locks", "x.lock")

	first, err := lockFileOrFallback(context.Background(), path, fallback, "the test lock")
	if err != nil {
		t.Fatalf("lock with an unusable directory: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	if _, err := lockFileOrFallback(ctx, path, fallback, "the test lock"); err == nil || !strings.Contains(err.Error(), "gave up waiting") {
		t.Errorf("a second holder that also fell back answered %v, want a wait that gave up", err)
	}

	first()

	second, err := lockFileOrFallback(context.Background(), path, fallback, "the test lock")
	if err != nil {
		t.Fatalf("lock after the first holder released it: %v", err)
	}

	second()
}

// TestLockDoesNotFallBackWhenHeld: a lock that is held, not unusable, is
// waited for and never taken on the fallback file.
func TestLockDoesNotFallBackWhenHeld(t *testing.T) {
	t.Parallel()

	path, fallback := filepath.Join(t.TempDir(), "x.lock"), filepath.Join(t.TempDir(), "x.lock")

	holder, err := LockFile(context.Background(), path, "the test lock")
	if err != nil {
		t.Fatal(err)
	}
	defer holder()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	_, err = lockFileOrFallback(ctx, path, fallback, "the test lock")

	var lockErr *LockError
	if !errors.As(err, &lockErr) || lockErr.Path != path || !strings.Contains(err.Error(), "gave up waiting") {
		t.Errorf("a held lock answered %v, want a wait on %s that gave up", err, path)
	}

	if _, err := os.Stat(fallback); !os.IsNotExist(err) {
		t.Errorf("the fallback lock file was created: %v", err)
	}
}

// TestFallbackLockPath: the fallback keeps the lock file's name, in the user's
// own directory in the temporary directory.
func TestFallbackLockPath(t *testing.T) {
	t.Parallel()

	got := fallbackLockPath(filepath.Join("cache", "terraform-provider-synology", "locks", "abc.lock"))

	own := "terraform-provider-synology"
	if runtime.GOOS != "windows" {
		own += "-" + strconv.Itoa(os.Geteuid())
	}

	if want := filepath.Join(os.TempDir(), own, "locks", "abc.lock"); got != want {
		t.Errorf("fallback = %s, want %s", got, want)
	}
}

// TestSerializeAcrossFallsBackFromUnusableCacheDirectory: with a file where
// the user's cache directory should be, SerializeAcross takes the lock on the
// fallback file, and a second caller waits for it there. It sets environment
// variables, so it does not run in parallel.
func TestSerializeAcrossFallsBackFromUnusableCacheDirectory(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	temp := t.TempDir()

	// os.UserCacheDir reads LocalAppData on Windows, XDG_CACHE_HOME or HOME
	// elsewhere; os.TempDir reads TMP, TEMP or TMPDIR.
	for _, name := range []string{"LocalAppData", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(name, blocker)
	}

	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, temp)
	}

	if !strings.HasPrefix(LockDir(), blocker) {
		t.Skipf("the cache directory %s does not follow the environment on this operating system", LockDir())
	}

	c, err := client.New(client.Config{Endpoint: "https://nas.example.com:5001"})
	if err != nil {
		t.Fatal(err)
	}

	key := "test/" + t.Name()

	unlock, err := SerializeAcross(context.Background(), c, key, "the test lock")
	if err != nil {
		t.Fatalf("SerializeAcross with an unusable cache directory: %v", err)
	}
	defer unlock()

	fallback := fallbackLockPath(LockPath(c, key))
	if !strings.HasPrefix(fallback, temp) {
		t.Fatalf("fallback %s is not in the temporary directory %s", fallback, temp)
	}

	if _, err := os.Stat(fallback); err != nil {
		t.Errorf("the fallback lock file: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	if _, err := SerializeAcross(ctx, c, key, "the test lock"); err == nil || !strings.Contains(err.Error(), "gave up waiting") {
		t.Errorf("a second caller answered %v, want a wait on the fallback that gave up", err)
	}
}

// TestOpenNever: only an error no process could get past sends the lock to
// the fallback file; one that may pass could come while another process holds
// the lock file.
func TestOpenNever(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		err  error
		want bool
	}{
		{&fs.PathError{Op: "open", Path: "x.lock", Err: fs.ErrPermission}, true},
		{&fs.PathError{Op: "open", Path: "x.lock", Err: syscall.EROFS}, true},
		{&fs.PathError{Op: "open", Path: "x.lock", Err: syscall.ENOTDIR}, true},
		{&fs.PathError{Op: "open", Path: "x.lock", Err: syscall.EMFILE}, false},
		{&fs.PathError{Op: "open", Path: "x.lock", Err: errors.New("the file is in use by another program")}, false},
	} {
		if got := openNever(c.err); got != c.want {
			t.Errorf("openNever(%v) = %t, want %t", c.err, got, c.want)
		}
	}
}

// A temporary directory nobody made, as TMPDIR can name one, is created with
// the lock directory in it.
func TestLockCreatesMissingTempDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not", "there")
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, missing)
	}

	unlock, err := LockFile(context.Background(), filepath.Join(tempLockDir(), "x.lock"), "the test lock")
	if err != nil {
		t.Fatal(err)
	}

	unlock()
}

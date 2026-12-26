package dsm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Cross-process locks. Serialize orders the writes of one provider process;
// Terraform runs one provider process per configuration, so two runs, or two
// configurations in one run, against the same DSM do not see each other's
// mutexes. SerializeAcross adds a lock the operating system holds on a file,
// which every process of the same user on the same machine sees, and which
// the kernel releases when the process ends, however it ends.

// lockPollMin and lockPollMax bound how long a waiting lock sleeps between
// attempts.
const (
	lockPollMin = 25 * time.Millisecond
	lockPollMax = 500 * time.Millisecond
)

// LockError is a cross-process lock the provider could not take. Its message
// carries fixed text, the lock file's path and the locked object's name only.
type LockError struct {
	// Path is the lock file, or its directory.
	Path string
	What string
	// unusable is set when the directory could not be created or trusted, or the file
	// can never be opened there (see openNever), as opposed to a lock that
	// was not free or an error that may pass.
	unusable bool
}

func (e *LockError) Error() string {
	return e.What + " (lock file " + e.Path + ")"
}

// SafeError marks the message as free of secrets.
func (e *LockError) SafeError() {}

// LockDir returns the directory that holds the provider's lock files:
// terraform-provider-synology/locks in the user's cache directory
// (os.UserCacheDir), or the user's own in the temporary directory when the user
// has no cache directory.
func LockDir() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return tempLockDir()
	}

	return filepath.Join(base, "terraform-provider-synology", "locks")
}

// tempLockDir is the user's lock directory in the temporary directory. Outside
// Windows every user of the machine shares the temporary directory, so the name
// carries the user's id; os.Geteuid has none, -1, on Windows.
func tempLockDir() string {
	name := "terraform-provider-synology"
	if uid := os.Geteuid(); uid >= 0 {
		name += "-" + strconv.Itoa(uid)
	}

	return filepath.Join(os.TempDir(), name, "locks")
}

// LockPath returns the lock file for key on c's endpoint: a SHA-256 hash of
// both, so the name reveals neither. Endpoint and key are compared without
// case, so two spellings of one DSM name lock the same file.
func LockPath(c *client.Client, key string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(c.Endpoint()) + "\x00" + strings.ToLower(key)))

	return filepath.Join(LockDir(), hex.EncodeToString(sum[:])+".lock")
}

// SerializeAcross holds the lock for key on c until the returned function is
// called: first a lock the operating system holds on the file LockPath names
// (or on the same name in the temporary directory, when the user's cache
// directory cannot hold it), which serialises every provider process of this
// user on this machine that writes to the same endpoint, then the in-process
// lock Serialize takes. The file lock alone keeps callers of SerializeAcross
// apart, also within one process; the second is for code that takes key with
// Serialize only. The unlock releases them in reverse order, and may be called
// more than once. It waits until the lock is free or ctx is done; on an error
// it holds nothing.
func SerializeAcross(ctx context.Context, c *client.Client, key, name string) (unlock func(), err error) {
	path := LockPath(c, key)

	release, err := lockFileOrFallback(ctx, path, fallbackLockPath(path), name)
	if err != nil {
		return nil, err
	}

	inProcess := Serialize(c, key)

	var once sync.Once

	return func() {
		once.Do(func() {
			inProcess()
			release()
		})
	}, nil
}

// fallbackLockPath is where a lock file goes when the user's cache directory
// cannot hold it: the same name in the temporary directory. Every process of
// the user whose cache directory is unusable falls back to the same file.
func fallbackLockPath(path string) string {
	return filepath.Join(tempLockDir(), filepath.Base(path))
}

// lockFileOrFallback locks path, or fallback when path's directory cannot be
// created or the file can never be opened there. A lock that is not free, or
// an error that may pass, never falls back: the waiter would hold another
// file than the holder.
func lockFileOrFallback(ctx context.Context, path, fallback, name string) (func(), error) {
	release, err := LockFile(ctx, path, name)

	var lockErr *LockError
	if err == nil || fallback == path || !errors.As(err, &lockErr) || !lockErr.unusable {
		return release, err
	}

	return LockFile(ctx, fallback, name)
}

// LockFile takes an exclusive lock the operating system holds on the file at
// path (LockFileEx on Windows, flock elsewhere), creating the file and its
// directory, and holds it until the returned function is called, which may be
// called more than once. Every call opens its own handle, so two calls in one
// process exclude each other as two processes do. It tries again until the
// lock is free or ctx is done. name says in errors what the lock is for. The
// file is never removed: removing it could let two processes lock two
// different files of the same name.
func LockFile(ctx context.Context, path, name string) (unlock func(), err error) {
	dir := filepath.Dir(path)
	cannotCreate := &LockError{Path: dir, What: "cannot create the lock directory for " + name, unusable: true}

	// The name of the directory in the temporary directory can be guessed, so
	// another user may have made it first, to hold the locks or to plant links.
	// It is checked before anything is created in it: MkdirAll follows a link.
	if dir == tempLockDir() {
		top := filepath.Dir(dir)

		// The temporary directory itself may be missing, as when TMPDIR names
		// one nobody made.
		if err := os.MkdirAll(filepath.Dir(top), 0o700); err != nil {
			return nil, cannotCreate
		}

		if err := os.Mkdir(top, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, cannotCreate
		}

		if !ownDirectory(top) {
			return nil, &LockError{Path: top, What: "the lock directory for " + name + " is not a directory only this user can write to", unusable: true}
		}
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, cannotCreate
	}

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // The path is the provider's own lock file.
	if err != nil {
		return nil, &LockError{Path: path, What: "cannot open the lock file for " + name, unusable: openNever(err)}
	}

	wait := lockPollMin

	for {
		locked, err := tryLock(f)
		if err != nil {
			_ = f.Close()

			if errors.Is(err, errLockUnsupported) {
				return nil, &LockError{Path: path, What: "cross-process locks are not supported on this operating system, so " + name + " cannot be locked"}
			}

			return nil, &LockError{Path: path, What: "cannot lock the lock file for " + name}
		}

		if locked {
			break
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()

			return nil, &LockError{Path: path, What: "gave up waiting for another Terraform run to release " + name}
		case <-timer.C:
		}

		wait = min(wait*2, lockPollMax)
	}

	var once sync.Once

	return func() {
		once.Do(func() {
			// Closing the handle releases the lock too; unlocking first
			// makes the release explicit.
			_ = releaseLock(f)
			_ = f.Close()
		})
	}, nil
}

// openNever reports an error opening a lock file that no process of the user
// could get past either, so none can hold the file: no permission, a read-only
// file system, or a file where a directory should be. An error that may pass,
// such as too many open files, may come while another process holds it. A
// directory that cannot be created does not exist, so nobody holds a lock in
// it.
func openNever(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.ENOTDIR)
}

// errLockUnsupported is tryLock's answer where the operating system offers no
// lock the provider uses.
var errLockUnsupported = errors.New("file locks are not supported")

//go:build !(windows || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris)

package dsm

import "os"

// tryLock reports that this operating system has no lock the provider uses.
func tryLock(*os.File) (bool, error) {
	return false, errLockUnsupported
}

// releaseLock has nothing to release.
func releaseLock(*os.File) error {
	return nil
}

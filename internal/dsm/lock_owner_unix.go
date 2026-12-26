//go:build unix

package dsm

import (
	"os"
	"syscall"
)

// ownDirectory reports whether path is a directory, not a link to one, that
// belongs to this user and that nobody else can write to.
func ownDirectory(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return false
	}

	stat, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(stat.Uid) == os.Geteuid()
}

//go:build !windows

package client

import (
	"errors"
	"syscall"
)

// isReset reports whether err is a connection the other end reset.
func isReset(err error) bool {
	return errors.Is(err, syscall.ECONNRESET)
}

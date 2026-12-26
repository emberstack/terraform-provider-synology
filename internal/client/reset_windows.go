package client

import (
	"errors"
	"syscall"
)

// isReset reports whether err is a connection the other end reset. Winsock has
// an error number of its own for it; syscall.ECONNRESET is one Go made up here,
// which no call returns.
func isReset(err error) bool {
	return errors.Is(err, syscall.WSAECONNRESET)
}

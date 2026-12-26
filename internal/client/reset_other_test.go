//go:build !windows

package client

import (
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
)

// A connection the other end reset is reported as one, however deep the error
// number sits, and no other failure is.
func TestResetConnectionCause(t *testing.T) {
	t.Parallel()

	read := func(err error) error {
		return &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", err)}
	}

	for name, tc := range map[string]struct {
		err  error
		want TransportCause
	}{
		"reset":         {read(syscall.ECONNRESET), CauseReset},
		"another errno": {read(syscall.EPIPE), CauseOther},
		"no errno":      {errors.New("reset"), CauseOther},
	} {
		if got := classifyTransport(tc.err); got != tc.want {
			t.Errorf("%s: cause %q, want %q", name, got, tc.want)
		}
	}
}

//go:build unix

package provider_test

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// A password file that is a device or a pipe is refused without being opened:
// reading /dev/zero never ends, and opening a pipe waits for a writer.
func TestPasswordFileMustBeRegular(t *testing.T) {
	t.Parallel()

	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, file := range map[string]string{"a device": "/dev/zero", "a pipe": pipe} {
		answer := make(chan error, 1)

		go func() {
			_, err := provider.ClientConfigFromEnv(mapEnv(map[string]string{provider.EnvPasswordFile: file}), "test")
			answer <- err
		}()

		select {
		case err := <-answer:
			if err == nil || !strings.Contains(err.Error(), "is not a regular file") {
				t.Errorf("%s: error = %v, want it refused as no regular file", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: still reading after 10 s", name)
		}
	}
}

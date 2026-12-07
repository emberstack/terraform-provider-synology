package acctest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// restoreBudget bounds how long a restored setting may take to show.
const restoreBudget = 30 * time.Second

// PreCheckSettings skips a test that writes settings DSM keeps once unless
// SYNOLOGY_ACC_WRITE_SETTINGS=1 allows them, on top of the write opt-ins.
// Such a test changes the test DSM's own configuration, and restores it with
// SettingsSnapshot.
func PreCheckSettings(t *testing.T) {
	t.Helper()
	PreCheckWrite(t)

	if os.Getenv(provider.EnvAccWriteSettings) != "1" {
		t.Skip(provider.EnvAccWriteSettings + "=1 is not set; settings write tests are opt-in")
	}
}

// SettingsSnapshot reads a setting group before the test and puts it back
// when the test ends, whatever its outcome: restore sends the snapshot, and
// read must then show it again within 30 s, or the test fails. read returns
// the writable settings only, in a form reflect.DeepEqual compares, so that
// values DSM computes do not count as a failed restore.
//
// Cleanups run last-in first-out: call it after Setup, so the restore runs
// before the sweeps.
func SettingsSnapshot[T any](t *testing.T, read func(context.Context) (T, error), restore func(context.Context, T) error) {
	t.Helper()

	before, err := read(context.Background())
	if err != nil {
		t.Fatalf("reading the settings before the test: %v", err)
	}

	t.Cleanup(func() {
		if err := restoreSettings(context.Background(), restoreBudget, before, read, restore); err != nil {
			t.Errorf("restoring the settings the test changed: %v; restore them by hand in DSM", err)
		}
	})
}

// restoreSettings sends before back unless DSM already shows it, and reads
// until it does.
func restoreSettings[T any](ctx context.Context, budget time.Duration, before T, read func(context.Context) (T, error), restore func(context.Context, T) error) error {
	now, err := read(ctx)
	if err == nil && reflect.DeepEqual(now, before) {
		return nil
	}

	writeErr := restore(ctx, before)

	done, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		got, err := read(ctx)
		if err != nil {
			return false, err
		}

		return reflect.DeepEqual(got, before), nil
	})

	// Values are not printed: a setting may be a secret.
	switch {
	case err != nil && writeErr != nil:
		return fmt.Errorf("the restore failed (%w) and could not be read back: %w", writeErr, err)
	case err != nil:
		return fmt.Errorf("the restore could not be read back: %w", err)
	case !done && writeErr != nil:
		return fmt.Errorf("DSM does not show the snapshot after the restore failed: %w", writeErr)
	case !done:
		return errors.New("DSM does not show the snapshot after the restore")
	}

	return nil
}

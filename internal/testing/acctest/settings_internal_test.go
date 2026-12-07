package acctest

import (
	"context"
	"errors"
	"testing"
)

func TestRestoreSettings(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	before := map[string]any{"enabled": true, "port": 445}

	type store struct {
		values  map[string]any
		writes  int
		applies bool
	}

	run := func(s *store) error {
		read := func(context.Context) (map[string]any, error) { return s.values, nil }
		restore := func(_ context.Context, v map[string]any) error {
			s.writes++
			if !s.applies {
				return errors.New("refused")
			}

			s.values = v

			return nil
		}

		return restoreSettings(ctx, 0, before, read, restore)
	}

	unchanged := &store{values: map[string]any{"enabled": true, "port": 445}, applies: true}
	if err := run(unchanged); err != nil || unchanged.writes != 0 {
		t.Errorf("unchanged settings: %v after %d writes; want no write", err, unchanged.writes)
	}

	changed := &store{values: map[string]any{"enabled": false, "port": 445}, applies: true}
	if err := run(changed); err != nil || changed.writes != 1 {
		t.Errorf("changed settings: %v after %d writes; want one write", err, changed.writes)
	}

	stuck := &store{values: map[string]any{"enabled": false, "port": 445}}
	if err := run(stuck); err == nil {
		t.Error("a restore DSM does not show passed")
	}

	failing := func(context.Context) (map[string]any, error) { return nil, errors.New("gone") }
	if err := restoreSettings(ctx, 0, before, failing, func(context.Context, map[string]any) error { return nil }); err == nil {
		t.Error("a restore that cannot be read back passed")
	}
}

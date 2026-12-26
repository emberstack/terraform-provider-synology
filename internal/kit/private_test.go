package kit_test

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// private is the framework's private state for one resource.
type private map[string][]byte

func (p private) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) { return p[key], nil }

func (p private) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	if len(value) == 0 {
		delete(p, key)
		return nil
	}

	p[key] = value

	return nil
}

// Each flag keeps the key on its own and reads back; markers with no flag set
// remove it.
func TestMarkersRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	for _, m := range []kit.Markers{{Missing: true}, {RenamePending: true}, {Missing: true, RenamePending: true}} {
		p := private{}

		if diags := kit.WriteMarkers(ctx, p, m); diags.HasError() {
			t.Fatalf("write %+v: %v", m, diags)
		}

		if len(p) != 1 {
			t.Fatalf("write %+v left %d keys, want 1", m, len(p))
		}

		got, diags := kit.ReadMarkers(ctx, p)
		if diags.HasError() || got.Missing != m.Missing || got.RenamePending != m.RenamePending || got.V != 1 {
			t.Errorf("read back %+v (%v), want the flags of %+v at version 1", got, diags, m)
		}

		if diags := kit.WriteMarkers(ctx, p, kit.Markers{}); diags.HasError() || len(p) != 0 {
			t.Errorf("clearing %+v left %d keys (%v)", m, len(p), diags)
		}
	}

	if got, diags := kit.ReadMarkers(ctx, private{}); diags.HasError() || got != (kit.Markers{}) {
		t.Errorf("empty private state reads %+v (%v)", got, diags)
	}
}

// Markers nobody can read count as none, with a warning.
func TestUnreadableMarkers(t *testing.T) {
	t.Parallel()

	got, diags := kit.ReadMarkers(context.Background(), private{"synology": []byte("{")})
	if got != (kit.Markers{}) || diags.HasError() || diags.WarningsCount() != 1 {
		t.Errorf("read %+v with %v; want none with one warning", got, diags)
	}
}

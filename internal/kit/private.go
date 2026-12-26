package kit

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// markersKey is the private-state key of a resource's markers. The binding to
// its NAS has its own, nasKey, so clearing one leaves the other.
const markersKey = "synology"

// Markers is what a resource notes in private state: typed flags only, never
// strings, so nothing secret or free-form can enter it.
type Markers struct {
	// V is the format version, always written as 1. Reading ignores it: there
	// has been no other.
	V int `json:"v"`
	// Missing marks a protected object that DSM no longer lists.
	Missing bool `json:"missing,omitempty"`
	// RenamePending marks an object Terraform renamed when DSM never showed
	// whether the rename took effect: the next read takes the name DSM shows.
	RenamePending bool `json:"rename_pending,omitempty"`
}

// PrivateReader is the read half of the framework's private state.
type PrivateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

// PrivateWriter is the write half of the framework's private state.
type PrivateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// ReadMarkers returns the markers in p, or none.
func ReadMarkers(ctx context.Context, p PrivateReader) (Markers, diag.Diagnostics) {
	if isNil(p) {
		return Markers{}, nil
	}

	raw, diags := p.GetKey(ctx, markersKey)
	if diags.HasError() || len(raw) == 0 {
		return Markers{}, diags
	}

	var m Markers
	if err := json.Unmarshal(raw, &m); err != nil {
		diags.AddWarning("Unreadable private state", "The provider's private state for this resource is not valid; it is treated as empty.")
		return Markers{}, diags
	}

	return m, diags
}

// WriteMarkers stores m in p. Markers with nothing set remove the key.
func WriteMarkers(ctx context.Context, p PrivateWriter, m Markers) diag.Diagnostics {
	if isNil(p) {
		return nil
	}

	if !m.Missing && !m.RenamePending {
		return p.SetKey(ctx, markersKey, nil)
	}

	m.V = 1

	raw, err := json.Marshal(m)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Cannot encode private state", "This is a provider bug.")

		return diags
	}

	return p.SetKey(ctx, markersKey, raw)
}

// isNil reports a nil interface or a nil pointer inside one; the framework
// hands resources a nil *privatestate.ProviderData in some operations.
func isNil(v any) bool {
	if v == nil {
		return true
	}

	rv := reflect.ValueOf(v)

	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

package kit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// A refused change sends nothing, reads DSM once, and leaves state to the
// caller; one that finds nothing to write saves what DSM shows.
func TestApplySettingsRefused(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		check   func(context.Context, int, *diag.Diagnostics)
		write   error
		save    bool
		summary string
		// built is whether Write ran.
		built bool
	}{
		"check": {
			check:   func(_ context.Context, _ int, diags *diag.Diagnostics) { diags.AddError("No such interface", "x") },
			summary: "No such interface",
		},
		"check warns": {
			check:   func(_ context.Context, _ int, diags *diag.Diagnostics) { diags.AddWarning("Careful", "x") },
			save:    true,
			summary: "Careful",
			built:   true,
		},
		"write":   {write: errors.New("not while SSH is off"), summary: "Writing DSM test settings", built: true},
		"nothing": {save: true, built: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				diags diag.Diagnostics
				reads int
				built bool
			)

			got, save := kit.ApplySettings(t.Context(), &diags, kit.SettingsWrite[int]{
				Kind:  "test settings",
				Read:  func(context.Context) (int, error) { reads++; return 7, nil },
				Check: tc.check,
				Write: func(context.Context, int) (bool, error) { built = true; return false, tc.write },
				Shows: func(int) bool { return true },
			})

			if save != tc.save || got != 7 || reads != 1 || built != tc.built {
				t.Errorf("ApplySettings = %d, %v after %d reads, Write ran: %v; want 7, %v, 1, %v", got, save, reads, built, tc.save, tc.built)
			}

			summary := ""
			if len(diags) == 1 {
				summary = diags[0].Summary()
			}

			if summary != tc.summary || len(diags) > 1 {
				t.Errorf("diagnostics %v, want one %q", diags, tc.summary)
			}
		})
	}
}

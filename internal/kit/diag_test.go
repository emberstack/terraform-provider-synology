package kit_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// A diagnostic shows the text of an error the provider vouches for, and only
// the type of any other, also of one that wraps a vouched one: its text may
// quote a URL or a request.
func TestDiagnosticsShowSafeErrorsOnly(t *testing.T) {
	t.Parallel()

	const canary = "canary-7d1e"

	for name, tc := range map[string]struct {
		err   error
		shown bool
	}{
		"foreign error":      {errors.New("Post https://admin:" + canary + "@nas.example.com"), false},
		"wrapped safe error": {fmt.Errorf("%s: %w", canary, &client.ConfigError{What: "x"}), false},
		"client error":       {&client.ConfigError{What: canary}, true},
		"problem":            {kit.Problemf("the share %q is missing", canary), true},
	} {
		var diags diag.Diagnostics

		kit.AddError(&diags, "Reading DSM", tc.err)
		kit.AddWarning(&diags, "Reading DSM", tc.err)

		if diags.ErrorsCount() != 1 || diags.WarningsCount() != 1 {
			t.Fatalf("%s: %v", name, diags)
		}

		for _, d := range diags {
			if strings.Contains(d.Detail(), canary) != tc.shown || strings.Contains(d.Detail(), "provider bug") == tc.shown {
				t.Errorf("%s: %s detail %q; want the error's text shown: %t", name, d.Severity(), d.Detail(), tc.shown)
			}
		}
	}
}

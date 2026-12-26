package kit_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// A value outside the allowed ones is refused with one message format, and a
// null or unknown value is left alone.
func TestValueValidators(t *testing.T) {
	t.Parallel()

	at := path.Root("mode")

	str := func(v validator.String, s types.String) diag.Diagnostics {
		var resp validator.StringResponse
		v.ValidateString(t.Context(), validator.StringRequest{Path: at, ConfigValue: s}, &resp)

		return resp.Diagnostics
	}
	number := func(v validator.Int64, n types.Int64) diag.Diagnostics {
		var resp validator.Int64Response
		v.ValidateInt64(t.Context(), validator.Int64Request{Path: at, ConfigValue: n}, &resp)

		return resp.Diagnostics
	}

	oneOf, between, notEmpty := kit.OneOf{"on", "off"}, kit.Between{1, 24}, kit.NotEmpty{}

	for name, tc := range map[string]struct {
		diags diag.Diagnostics
		want  string
	}{
		"one of":             {str(oneOf, types.StringValue("off")), ""},
		"none of":            {str(oneOf, types.StringValue("maybe")), `mode must be one of "on", "off"; got "maybe".`},
		"one of, null":       {str(oneOf, types.StringNull()), ""},
		"one of, unknown":    {str(oneOf, types.StringUnknown()), ""},
		"lowest":             {number(between, types.Int64Value(1)), ""},
		"highest":            {number(between, types.Int64Value(24)), ""},
		"below":              {number(between, types.Int64Value(0)), "mode must be between 1 and 24; got 0."},
		"above":              {number(between, types.Int64Value(25)), "mode must be between 1 and 24; got 25."},
		"between, unknown":   {number(between, types.Int64Unknown()), ""},
		"text":               {str(notEmpty, types.StringValue(" ")), ""},
		"empty":              {str(notEmpty, types.StringValue("")), "mode must not be empty."},
		"not empty, unknown": {str(notEmpty, types.StringUnknown()), ""},
	} {
		got := ""
		if len(tc.diags) > 0 {
			got = tc.diags[0].Detail()

			if tc.diags[0].Summary() != "Invalid mode" {
				t.Errorf("%s: summary %q", name, tc.diags[0].Summary())
			}
		}

		if got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

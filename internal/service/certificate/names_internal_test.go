package certificate

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// State keeps its list of subject alternative names when DSM lists the same
// names in another order or form, so that neither reads as a change, and
// takes DSM's list otherwise.
func TestNamesList(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	prior := stringList([]string{"192.0.2.10", "a.example.com", "2001:db8::1"}, &diags)

	for label, tc := range map[string]struct {
		prior  types.List
		listed []string
		want   types.List
	}{
		"same names, another order": {prior, []string{"a.example.com", "192.0.2.10", "2001:db8::1"}, prior},
		"same names, another form":  {prior, []string{"192.0.2.10", "a.example.com", "2001:0db8:0:0:0:0:0:1"}, prior},
		"another name":              {prior, []string{"b.example.com", "192.0.2.10", "2001:db8::1"}, stringList([]string{"b.example.com", "192.0.2.10", "2001:db8::1"}, &diags)},
		"a name less":               {prior, []string{"192.0.2.10", "a.example.com"}, stringList([]string{"192.0.2.10", "a.example.com"}, &diags)},
		"nothing before":            {types.ListNull(types.StringType), []string{"a.example.com"}, stringList([]string{"a.example.com"}, &diags)},
		"unknown before":            {types.ListUnknown(types.StringType), []string{"a.example.com"}, stringList([]string{"a.example.com"}, &diags)},
	} {
		if got := namesList(tc.prior, tc.listed, &diags); !got.Equal(tc.want) {
			t.Errorf("%s: %s, want %s", label, got, tc.want)
		}
	}

	if diags.HasError() {
		t.Fatal(diags)
	}
}

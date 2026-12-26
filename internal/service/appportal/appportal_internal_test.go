package appportal

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// A rule's source and destination take a wildcard, a trailing dot and a
// bracketed address, but no underscore.
func TestRuleHost(t *testing.T) {
	t.Parallel()

	for host, want := range map[string]string{
		"app.example.com":               "",
		"App.Example.COM":               "",
		"*.example.com":                 "",
		"app.example.com.":              "",
		"app_1.example.com":             "is not a host name or IP address",
		"localhost":                     "",
		"192.0.2.7":                     "",
		"2001:db8::1":                   "",
		"[2001:db8::1]":                 "",
		"":                              "is not a host name or IP address",
		"*":                             "is not a host name or IP address",
		"not a host":                    "is not a host name or IP address",
		"-app.example.com":              "is not a host name or IP address",
		strings.Repeat("a.", 127):       "is longer than 253 characters",
		strings.Repeat("a.", 126) + "a": "",
	} {
		if got := ruleHost.Problem(host); got != want {
			t.Errorf("Problem(%q) = %q, want %q", host, got, want)
		}
	}
}

// A protocol or HTTP version this provider does not know is not shown as one
// it does.
func TestUnknownNumbersShown(t *testing.T) {
	t.Parallel()

	for n, want := range map[int64]string{0: "http", 1: "https", 2: "2"} {
		if got := protocolName(n); got != want {
			t.Errorf("protocolName(%d) = %q, want %q", n, got, want)
		}
	}

	for n, want := range map[int64]string{0: "1.0", 1: "1.1", 2: "2"} {
		if got := httpVersionName(n); got != want {
			t.Errorf("httpVersionName(%d) = %q, want %q", n, got, want)
		}
	}
}

// A list may hold an object that is unknown until the apply: it reads as the
// zero model, and the objects after it keep their index.
func TestObjectsOfUnknownElement(t *testing.T) {
	t.Parallel()

	object := types.ObjectType{AttrTypes: headerTypes}
	header := types.ObjectValueMust(headerTypes, map[string]attr.Value{"name": types.StringValue("X-Test"), "value": types.StringValue("1")})

	for name, tc := range map[string]struct {
		list  types.List
		names []string
		all   bool
	}{
		"known":           {types.ListValueMust(object, []attr.Value{header}), []string{"X-Test"}, true},
		"unknown element": {types.ListValueMust(object, []attr.Value{types.ObjectUnknown(headerTypes), header}), []string{"", "X-Test"}, false},
		"unknown list":    {types.ListUnknown(object), nil, false},
		"null list":       {types.ListNull(object), nil, false},
	} {
		var diags diag.Diagnostics

		headers, all := objectsOf[headerModel](t.Context(), tc.list, &diags)

		var names []string
		for _, h := range headers {
			names = append(names, h.Name.ValueString())
		}

		if diags.HasError() || all != tc.all || !slices.Equal(names, tc.names) {
			t.Errorf("%s: names %q, all known %v, diagnostics %v", name, names, all, diags)
		}
	}
}

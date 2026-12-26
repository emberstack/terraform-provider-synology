package kit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// A null or unknown value is no value: a pointer to it is nil.
func TestKnownAndPointers(t *testing.T) {
	t.Parallel()

	for _, v := range []attr.Value{types.StringNull(), types.StringUnknown(), types.SetUnknown(types.StringType)} {
		if kit.Known(v) {
			t.Errorf("Known(%s)", v)
		}
	}

	if !kit.Known(types.StringValue("")) || !kit.Known(types.BoolValue(false)) {
		t.Error("a zero value counts as not known")
	}

	if kit.BoolPtr(types.BoolUnknown()) != nil || kit.Int64Ptr(types.Int64Unknown()) != nil || kit.StringPtr(types.StringUnknown()) != nil ||
		kit.BoolPtr(types.BoolNull()) != nil || kit.Int64Ptr(types.Int64Null()) != nil || kit.StringPtr(types.StringNull()) != nil {
		t.Error("a null or unknown value has a pointer")
	}

	if b, n, s := kit.BoolPtr(types.BoolValue(false)), kit.Int64Ptr(types.Int64Value(3)), kit.StringPtr(types.StringValue("x")); b == nil || *b ||
		n == nil || *n != 3 || s == nil || *s != "x" {
		t.Errorf("BoolPtr, Int64Ptr, StringPtr = %v, %v, %v", b, n, s)
	}
}

func TestDiffers(t *testing.T) {
	t.Parallel()

	one, two := 1, 2

	for name, tc := range map[string]struct {
		want, have *int
		differs    bool
	}{
		"unset":         {nil, &one, false},
		"same":          {&one, &one, false},
		"another":       {&one, &two, true},
		"DSM has no it": {&one, nil, true},
	} {
		if got := kit.Differs(tc.want, tc.have); got != tc.differs {
			t.Errorf("%s: Differs = %v", name, got)
		}
	}
}

func TestSetStrings(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	for name, tc := range map[string]struct {
		set  types.Set
		want []string
	}{
		"sorted":  {kit.StringSet([]string{"b", "a"}), []string{"a", "b"}},
		"empty":   {kit.StringSet(nil), []string{}},
		"null":    {types.SetNull(types.StringType), []string{}},
		"unknown": {types.SetUnknown(types.StringType), []string{}},
		"unknown element": {
			types.SetValueMust(types.StringType, []attr.Value{types.StringValue("a"), types.StringUnknown()}), []string{},
		},
	} {
		if got := kit.SetStrings(t.Context(), tc.set, &diags); got == nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: SetStrings = %#v, want %q", name, got, tc.want)
		}
	}

	if diags.HasError() {
		t.Errorf("diagnostics: %v", diags)
	}
}

func TestSecretRotates(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		plan, state types.Int64
		want        bool
	}{
		"first":     {types.Int64Value(1), types.Int64Null(), true},
		"same":      {types.Int64Value(1), types.Int64Value(1), false},
		"changed":   {types.Int64Value(2), types.Int64Value(1), true},
		"removed":   {types.Int64Null(), types.Int64Value(1), false},
		"not known": {types.Int64Unknown(), types.Int64Value(1), false},
	} {
		if got := kit.SecretRotates(tc.plan, tc.state); got != tc.want {
			t.Errorf("%s: SecretRotates = %v", name, got)
		}
	}

	if !kit.SecretMissing(types.StringNull()) || !kit.SecretMissing(types.StringValue("")) ||
		kit.SecretMissing(types.StringUnknown()) || kit.SecretMissing(types.StringValue("x")) {
		t.Error("SecretMissing: want true for null and empty only")
	}
}

func TestCheckSecretVersion(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		value   types.String
		version types.Int64
		want    string
	}{
		"both":                  {types.StringValue("x"), types.Int64Value(1), ""},
		"neither":               {types.StringNull(), types.Int64Null(), ""},
		"no version":            {types.StringValue("x"), types.Int64Null(), "Missing secret_wo_version"},
		"no value":              {types.StringNull(), types.Int64Value(1), "secret_wo_version without secret_wo"},
		"unknown, no version":   {types.StringUnknown(), types.Int64Null(), ""},
		"no value, unknown one": {types.StringNull(), types.Int64Unknown(), ""},
	} {
		var diags diag.Diagnostics

		kit.CheckSecretVersion("secret_wo", tc.value, tc.version, &diags)

		var got []string
		for _, d := range diags {
			got = append(got, d.Summary())
		}

		if strings.Join(got, "; ") != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestEpochTime(t *testing.T) {
	t.Parallel()

	zero, second := int64(0), int64(1)

	for _, none := range []*int64{nil, &zero} {
		if got := kit.EpochTime(none); !got.IsNull() {
			t.Errorf("no time shows as %s", got)
		}
	}

	if got := kit.EpochTime(&second).ValueString(); got != "1970-01-01T00:00:01Z" {
		t.Errorf("one second shows as %q", got)
	}
}

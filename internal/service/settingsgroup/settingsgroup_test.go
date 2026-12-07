package settingsgroup_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// testDef is a setting group with one setting of each kind and one secret.
// It never reaches DSM: Read and Send are not called offline.
func testDef(validated *settingsgroup.Values) settingsgroup.Def {
	return settingsgroup.Def{
		TypeName:    "test_group",
		Group:       "test_group",
		Kind:        "test settings",
		Description: "A test-only setting group.",
		Settings: []settingsgroup.Setting{
			{Name: "flag", Kind: settingsgroup.Bool, Description: "A bool."},
			{Name: "limit", Kind: settingsgroup.Int, Description: "An int."},
			{Name: "label", Kind: settingsgroup.String, Description: "A string."},
			{Name: "tags", Kind: settingsgroup.StringSet, Description: "A set of strings."},
			{Name: "days", Kind: settingsgroup.IntSet, Description: "A set of ints."},
		},
		Secrets: []settingsgroup.Secret{
			{Name: "password_wo", Description: "A password."},
		},
		Validate: func(want settingsgroup.Values, _ *diag.Diagnostics) {
			*validated = want
		},
	}
}

func schemaOf(t *testing.T, r resource.Resource) schema.Schema {
	t.Helper()

	var resp resource.SchemaResponse

	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}

	return resp.Schema
}

func TestSchema(t *testing.T) {
	t.Parallel()

	var validated settingsgroup.Values

	r := settingsgroup.New(testDef(&validated))
	s := schemaOf(t, r)

	if d := s.ValidateImplementation(context.Background()); d.HasError() {
		t.Fatalf("schema implementation: %v", d)
	}

	var meta resource.MetadataResponse

	r.Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "synology"}, &meta)

	if meta.TypeName != "synology_test_group" {
		t.Errorf("type name %q, want synology_test_group", meta.TypeName)
	}

	if want := "A test-only setting group. " + kit.SettingsDescription("test_group"); s.Description != want {
		t.Errorf("description %q, want %q", s.Description, want)
	}

	names := make([]string, 0, len(s.Attributes))
	for name := range s.Attributes {
		names = append(names, name)
	}

	slices.Sort(names)

	if want := []string{"days", "flag", "id", "label", "limit", "password_wo", "password_wo_version", "tags"}; !slices.Equal(names, want) {
		t.Fatalf("attributes %v, want %v", names, want)
	}

	if a, ok := s.Attributes["flag"].(schema.BoolAttribute); !ok || !a.Optional || !a.Computed || a.Description != "A bool." {
		t.Errorf("flag: %#v", s.Attributes["flag"])
	}

	if a, ok := s.Attributes["limit"].(schema.Int64Attribute); !ok || !a.Optional || !a.Computed {
		t.Errorf("limit: %#v", s.Attributes["limit"])
	}

	if a, ok := s.Attributes["label"].(schema.StringAttribute); !ok || !a.Optional || !a.Computed {
		t.Errorf("label: %#v", s.Attributes["label"])
	}

	if a, ok := s.Attributes["tags"].(schema.SetAttribute); !ok || !a.ElementType.Equal(types.StringType) || !a.Optional || !a.Computed {
		t.Errorf("tags: %#v", s.Attributes["tags"])
	}

	if a, ok := s.Attributes["days"].(schema.SetAttribute); !ok || !a.ElementType.Equal(types.Int64Type) || !a.Optional || !a.Computed {
		t.Errorf("days: %#v", s.Attributes["days"])
	}

	if a, ok := s.Attributes["password_wo"].(schema.StringAttribute); !ok || !a.WriteOnly || !a.Sensitive || !a.Optional || a.Computed {
		t.Errorf("password_wo: %#v", s.Attributes["password_wo"])
	}

	if a, ok := s.Attributes["password_wo_version"].(schema.Int64Attribute); !ok || !a.Optional || a.Computed || a.WriteOnly {
		t.Errorf("password_wo_version: %#v", s.Attributes["password_wo_version"])
	}
}

// config builds a configuration of s from vals; every other attribute is null.
func config(t *testing.T, s schema.Schema, vals map[string]tftypes.Value) tfsdk.Config {
	t.Helper()

	typ, ok := s.Type().TerraformType(context.Background()).(tftypes.Object)
	if !ok {
		t.Fatalf("schema type is not an object")
	}

	attrs := map[string]tftypes.Value{}
	for name, at := range typ.AttributeTypes {
		attrs[name] = tftypes.NewValue(at, nil)
		if v, ok := vals[name]; ok {
			attrs[name] = v
		}
	}

	return tfsdk.Config{Schema: s, Raw: tftypes.NewValue(typ, attrs)}
}

func TestValidateConfigPairsSecretAndVersion(t *testing.T) {
	t.Parallel()

	password := tftypes.NewValue(tftypes.String, "x")
	version := tftypes.NewValue(tftypes.Number, 1)

	cases := map[string]struct {
		vals    map[string]tftypes.Value
		wantErr bool
	}{
		"both set":          {map[string]tftypes.Value{"password_wo": password, "password_wo_version": version}, false},
		"neither set":       {nil, false},
		"secret alone":      {map[string]tftypes.Value{"password_wo": password}, true},
		"version alone":     {map[string]tftypes.Value{"password_wo_version": version}, true},
		"secret unknown":    {map[string]tftypes.Value{"password_wo": tftypes.NewValue(tftypes.String, tftypes.UnknownValue)}, false},
		"version unknown":   {map[string]tftypes.Value{"password_wo": password, "password_wo_version": tftypes.NewValue(tftypes.Number, tftypes.UnknownValue)}, false},
		"unknown, no other": {map[string]tftypes.Value{"password_wo_version": tftypes.NewValue(tftypes.Number, tftypes.UnknownValue)}, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var validated settingsgroup.Values

			r, ok := settingsgroup.New(testDef(&validated)).(resource.ResourceWithValidateConfig)
			if !ok {
				t.Fatal("the resource does not validate its configuration")
			}

			var resp resource.ValidateConfigResponse

			r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: config(t, schemaOf(t, r), tc.vals)}, &resp)

			if !tc.wantErr {
				if resp.Diagnostics.HasError() {
					t.Fatalf("unexpected error: %v", resp.Diagnostics)
				}

				if validated == nil {
					t.Error("Validate was not called")
				}

				return
			}

			errs := resp.Diagnostics.Errors()
			if len(errs) != 1 {
				t.Fatalf("%d errors, want 1: %v", len(errs), resp.Diagnostics)
			}

			withPath, ok := errs[0].(diag.DiagnosticWithPath)
			if !ok || !withPath.Path().Equal(path.Root("password_wo_version")) {
				t.Errorf("error %v is not on password_wo_version", errs[0])
			}

			if got, want := errs[0].Summary(), "Set password_wo and password_wo_version together"; got != want {
				t.Errorf("summary %q, want %q", got, want)
			}

			if validated != nil {
				t.Error("Validate ran although the secret and its version do not pair")
			}
		})
	}
}

func TestValidateConfigPassesKnownSettings(t *testing.T) {
	t.Parallel()

	var validated settingsgroup.Values

	r, ok := settingsgroup.New(testDef(&validated)).(resource.ResourceWithValidateConfig)
	if !ok {
		t.Fatal("the resource does not validate its configuration")
	}

	vals := map[string]tftypes.Value{
		"flag":  tftypes.NewValue(tftypes.Bool, true),
		"limit": tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
		"tags": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, []tftypes.Value{
			tftypes.NewValue(tftypes.String, "b"), tftypes.NewValue(tftypes.String, "a"),
		}),
		"days": tftypes.NewValue(tftypes.Set{ElementType: tftypes.Number}, []tftypes.Value{
			tftypes.NewValue(tftypes.Number, 3), tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
		}),
	}

	var resp resource.ValidateConfigResponse

	r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: config(t, schemaOf(t, r), vals)}, &resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}

	// Unknown and unset settings, and a set with an unknown element, are left
	// out; a set arrives sorted.
	tags, _ := validated["tags"].([]string)
	if len(validated) != 2 || validated["flag"] != true || !slices.Equal(tags, []string{"a", "b"}) {
		t.Errorf("Validate saw %v, want flag and the sorted tags only", validated)
	}

	if b := settingsgroup.BoolOf(validated, "flag"); b == nil || !*b {
		t.Errorf("BoolOf(flag) = %v, want true", b)
	}

	if n := settingsgroup.IntOf(validated, "limit"); n != nil {
		t.Errorf("IntOf(limit) = %v, want nil", *n)
	}
}

package provider

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// A string of the provider block set to "" is unset, and its variable applies,
// as when a module passes on a variable that defaults to "". A false or an
// empty set is a value: it switches its variable off.
func TestEmptyValueInTheBlock(t *testing.T) {
	t.Parallel()

	env := Env(func(name string) (string, bool) {
		v, ok := map[string]string{
			EnvEndpoint: "https://nas.example.com:5001", EnvUsername: "tf", EnvCAFile: "ca.pem", EnvTimeout: "90s",
			EnvTLSSPKISHA256: "pin", EnvInsecureSkipVerify: "true",
		}[name]

		return v, ok
	})

	empty, no := types.StringValue(""), types.BoolValue(false)

	cfg, err := clientConfig(synologyProviderModel{
		Endpoint: empty, Username: empty, CAFile: empty, Timeout: empty, InsecureSkipVerify: no,
		TLSSPKISHA256: types.SetValueMust(types.StringType, []attr.Value{}),
	}, env, "test")
	if err != nil {
		t.Fatal(err)
	}

	for name, ok := range map[string]bool{
		"endpoint":             cfg.Endpoint == "https://nas.example.com:5001",
		"username":             cfg.Username == "tf",
		"ca_file":              cfg.CAFile == "ca.pem",
		"timeout":              cfg.Timeout == 90*time.Second,
		"insecure_skip_verify": !cfg.InsecureSkipVerify,
		"tls_spki_sha256":      len(cfg.TLSSPKISHA256) == 0,
	} {
		if !ok {
			t.Errorf("%s: got %+v", name, cfg)
		}
	}
}

// Validation has nothing to say about an empty string either.
func TestValidateEmptyStringsInTheBlock(t *testing.T) {
	t.Parallel()

	p := &synologyProvider{env: func(string) (string, bool) { return "", false }}

	var got provider.SchemaResponse
	p.Schema(t.Context(), provider.SchemaRequest{}, &got)

	object := got.Schema.Type().TerraformType(t.Context()).(tftypes.Object)

	for _, name := range []string{"endpoint", "username", "ca_file", "timeout"} {
		values := map[string]tftypes.Value{}
		for other, typ := range object.AttributeTypes {
			values[other] = tftypes.NewValue(typ, nil)
		}

		values[name] = tftypes.NewValue(tftypes.String, "")

		var resp provider.ValidateConfigResponse

		p.ValidateConfig(t.Context(), provider.ValidateConfigRequest{
			Config: tfsdk.Config{Schema: got.Schema, Raw: tftypes.NewValue(object, values)},
		}, &resp)

		if len(resp.Diagnostics) != 0 {
			t.Errorf("%s = \"\": %v", name, resp.Diagnostics)
		}
	}
}

// Configure refuses every attribute that is not known yet, also one that is
// known only in part, and names it.
func TestUnknownProviderConfiguration(t *testing.T) {
	t.Parallel()

	p := &synologyProvider{env: func(string) (string, bool) { return "", false }}

	var got provider.SchemaResponse
	p.Schema(t.Context(), provider.SchemaRequest{}, &got)

	object := got.Schema.Type().TerraformType(t.Context()).(tftypes.Object)

	for name, a := range got.Schema.Attributes {
		values := map[string]tftypes.Value{}
		for other, typ := range object.AttributeTypes {
			values[other] = tftypes.NewValue(typ, nil)
		}

		unknown := tftypes.NewValue(object.AttributeTypes[name], tftypes.UnknownValue)
		if _, isSet := a.(schema.SetAttribute); isSet {
			unknown = tftypes.NewValue(object.AttributeTypes[name], []tftypes.Value{tftypes.NewValue(tftypes.String, tftypes.UnknownValue)})
		}

		values[name] = unknown

		var resp provider.ConfigureResponse
		p.Configure(t.Context(), provider.ConfigureRequest{Config: tfsdk.Config{Raw: tftypes.NewValue(object, values), Schema: got.Schema}}, &resp)

		if resp.Diagnostics.ErrorsCount() != 1 || resp.Diagnostics[0].Summary() != "Unknown provider configuration" {
			t.Errorf("%s: %v", name, resp.Diagnostics)
			continue
		}

		if d, ok := resp.Diagnostics[0].(diag.DiagnosticWithPath); !ok || d.Path().String() != name {
			t.Errorf("%s: the diagnostic is not on the attribute", name)
		}
	}
}

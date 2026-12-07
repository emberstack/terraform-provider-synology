package provider_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	actionschema "github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// credentialName matches attribute names that look like they hold a secret.
var credentialName = regexp.MustCompile(`passw|secret|otp|token|private`)

// typeName is the shape of every resource, data source and action type.
var typeName = regexp.MustCompile(`^synology_[a-z0-9]+(_[a-z0-9]+)*$`)

// TestSchemas validates every schema and holds the rules every resource, data
// source and action follows: the provider block takes no credential; a
// resource attribute that looks like one is write-only and sensitive, or its
// write-only version; an action takes none. Booleans and integers cannot hold
// a secret, so their names are free.
func TestSchemas(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	p := provider.New("test", provider.WithFamily(testFamily()))()

	resp := &fwprovider.SchemaResponse{}
	p.Schema(ctx, fwprovider.SchemaRequest{}, resp)

	if diags := resp.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Fatalf("provider schema: %v", diags)
	}

	for name := range resp.Schema.Attributes {
		if credentialName.MatchString(name) {
			t.Errorf("provider attribute %q looks like a credential; credentials come from the environment only", name)
		}
	}

	for _, newDataSource := range p.DataSources(ctx) {
		ds := newDataSource()

		meta := &datasource.MetadataResponse{}
		ds.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: provider.TypeName}, meta)
		checkTypeName(t, meta.TypeName)

		dsResp := &datasource.SchemaResponse{}
		ds.Schema(ctx, datasource.SchemaRequest{}, dsResp)

		if diags := dsResp.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Errorf("%s schema: %v", meta.TypeName, diags)
		}
	}

	for _, newResource := range p.Resources(ctx) {
		r := newResource()

		meta := &fwresource.MetadataResponse{}
		r.Metadata(ctx, fwresource.MetadataRequest{ProviderTypeName: provider.TypeName}, meta)
		checkTypeName(t, meta.TypeName)

		rResp := &fwresource.SchemaResponse{}
		r.Schema(ctx, fwresource.SchemaRequest{}, rResp)

		if diags := rResp.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Errorf("%s schema: %v", meta.TypeName, diags)
		}

		for name, attr := range rResp.Schema.Attributes {
			if !credentialName.MatchString(name) || strings.HasSuffix(name, "_wo_version") {
				continue
			}

			switch a := attr.(type) {
			case schema.BoolAttribute, schema.Int64Attribute:
			case schema.StringAttribute:
				if !a.WriteOnly || !a.Sensitive {
					t.Errorf("%s attribute %q looks like a credential but is not write-only and sensitive", meta.TypeName, name)
				}
			default:
				t.Errorf("%s attribute %q looks like a credential but is not a write-only, sensitive string", meta.TypeName, name)
			}
		}

		if _, ok := r.(fwresource.ResourceWithIdentity); !ok {
			t.Errorf("%s has no resource identity", meta.TypeName)
		}

		if _, ok := r.(fwresource.ResourceWithImportState); !ok {
			t.Errorf("%s cannot be imported", meta.TypeName)
		}
	}

	actions := p.(fwprovider.ProviderWithActions).Actions(ctx)
	if len(actions) == 0 {
		t.Error("no actions to check; the test family's action is missing")
	}

	for _, newAction := range actions {
		a := newAction()

		meta := &action.MetadataResponse{}
		a.Metadata(ctx, action.MetadataRequest{ProviderTypeName: provider.TypeName}, meta)
		checkTypeName(t, meta.TypeName)

		aResp := &action.SchemaResponse{}
		a.Schema(ctx, action.SchemaRequest{}, aResp)

		if diags := aResp.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Errorf("%s schema: %v", meta.TypeName, diags)
		}

		for name, attr := range aResp.Schema.Attributes {
			if !credentialName.MatchString(name) {
				continue
			}

			switch attr.(type) {
			case actionschema.BoolAttribute, actionschema.Int64Attribute:
			default:
				t.Errorf("action %s attribute %q looks like a credential; actions take none", meta.TypeName, name)
			}
		}
	}
}

func checkTypeName(t *testing.T, name string) {
	t.Helper()

	if !typeName.MatchString(name) {
		t.Errorf("type %q is not synology_<snake_case>", name)
	}
}

func TestProviderConfigValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		block string
		want  string
	}{
		"plain HTTP":       {`endpoint = "http://nas.example.com:5000"`, `endpoint\s+must\s+use\s+https`},
		"path in endpoint": {`endpoint = "https://nas.example.com:5001/webapi"`, `origin\s+only`},
		"conflicting TLS":  {`endpoint = "https://nas.example.com:5001"` + "\n  ca_file = \"ca.pem\"\n  insecure_skip_verify = true", `mutually\s+exclusive`},
		"bad timeout":      {`endpoint = "https://nas.example.com:5001"` + "\n  timeout = \"soon\"", `positive\s+Go\s+duration`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(nil),
				Steps: []resource.TestStep{{
					Config:      "provider \"synology\" {\n  " + tc.block + "\n}\n\ndata \"synology_api_info\" \"all\" {}\n",
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

func TestPasswordFromFile(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	file := filepath.Join(t.TempDir(), "dsm-password")
	if err := os.WriteFile(file, []byte(f.Password+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(map[string]string{provider.EnvUsername: f.Username, provider.EnvPasswordFile: file}),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_groups" "all" {}`),
			Check:  resource.TestCheckResourceAttr("data.synology_groups.all", "groups.#", "3"),
		}},
	})
}

func TestPasswordSourcesConflict(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvPasswordFile, filepath.Join(t.TempDir(), "unused"))),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `data "synology_groups" "all" {}`),
			ExpectError: regexp.MustCompile(`both SYNOLOGY_PASSWORD and SYNOLOGY_PASSWORD_FILE are set`),
		}},
	})
}

func TestMissingCredentials(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(nil),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `data "synology_groups" "all" {}`),
			ExpectError: regexp.MustCompile(`credentials\s+are\s+not\s+set:\s+set\s+username\s+or\s+SYNOLOGY_USERNAME`),
		}},
	})
}

func TestSignInErrors(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		loginCode int
		password  string
		want      string
	}{
		"wrong password":       {password: "wrong", want: `DSM sign-in as "tf-test" failed: DSM error 400`},
		"2FA account":          {loginCode: 403, want: `requires\s+2-factor\s+authentication`},
		"2FA enforced":         {loginCode: 406, want: `exclude\s+it\s+from\s+enforcement`},
		"blocked by AutoBlock": {loginCode: 407, want: `Auto\s+Block`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.LoginCode = tc.loginCode

			password := f.Password
			if tc.password != "" {
				password = tc.password
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(map[string]string{provider.EnvUsername: f.Username, provider.EnvPassword: password}),
				Steps: []resource.TestStep{{
					Config:      acctest.FakeConfig(f, `data "synology_users" "all" {}`),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			if f.Logins() != 1 {
				t.Errorf("signed in %d times; a rejected sign-in must not be repeated", f.Logins())
			}
		})
	}
}

// TestWritePrefixIsEnforced proves the provider hands SYNOLOGY_ACC_WRITE_PREFIX
// to the client, which is what keeps acceptance tests on their own objects.
func TestWritePrefixIsEnforced(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, acctest.Prefix)),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, "resource \"synology_group\" \"test\" {\n  name = \"not-a-test-group\"\n}\n"),
			ExpectError: regexp.MustCompile(`write\s+guard:\s+target\s+"not-a-test-group"\s+does\s+not\s+start\s+with\s+"tfacc-"`),
		}},
	})

	if f.Calls("SYNO.Core.Group.create") != 0 {
		t.Errorf("the create was sent despite the write guard")
	}
}

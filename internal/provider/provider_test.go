package provider_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	actionschema "github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// credentialName matches attribute names that look like they hold a secret.
var credentialName = regexp.MustCompile(`passw|secret|otp|token|private`)

// notCredential lists the data source attributes that credentialName matches
// although they hold no secret.
var notCredential = []string{"password_last_changed"}

// The attribute names a new type does not use: a switch is <x>_enabled, a time
// zone time_zone, and a moment <x>_at, as RFC 3339. start_time, a time of day,
// is no moment.
var (
	switchName = regexp.MustCompile(`^(enable|disable)_`)
	momentName = regexp.MustCompile(`_time$`)
)

// releasedNames are the attributes, by type, released under such a name.
// Renaming one breaks state or configurations; never add to this list.
var releasedNames = map[string][]string{
	"synology_config_backup":          {"last_check_time", "last_success_time"},
	"synology_container_network":      {"enable_ipv6"},
	"synology_container_networks":     {"networks.enable_ipv6"},
	"synology_filestation_cloud_init": {"created_time"},
	"synology_filestation_file":       {"created_time"},
	"synology_filestation_folder":     {"created_time"},
	"synology_filestation_iso":        {"created_time"},
	"synology_filestation_path":       {"accessed_time", "changed_time", "created_time", "modified_time"},
	"synology_tasks":                  {"tasks.next_trigger_time"},
	"synology_time":                   {"timezone"},
}

// typeName is the shape of every resource, data source and action type.
var typeName = regexp.MustCompile(`^synology_[a-z0-9]+(_[a-z0-9]+)*$`)

// TestSchemas validates every schema and holds the rules every resource, data
// source and action follows, at every depth: the provider block takes no
// credential; a resource attribute that looks like one is write-only and
// sensitive, or its write-only version; a data source and an action have none.
// Booleans and integers cannot hold a secret, so their names are free. A
// resource attribute is write-only exactly when its name ends in _wo.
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

		for _, a := range dataSourceAttributes("", dsResp.Schema.Attributes) {
			checkAttributeName(t, meta.TypeName, a)

			if a.credential() && !slices.Contains(notCredential, a.name) {
				t.Errorf("data source %s attribute %q looks like a credential; state would keep it", meta.TypeName, a.path)
			}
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

		for _, a := range resourceAttributes("", rResp.Schema.Attributes, rResp.Schema.Blocks) {
			checkAttributeName(t, meta.TypeName, a)

			switch {
			case a.writeOnly != strings.HasSuffix(a.name, "_wo"):
				t.Errorf("%s attribute %q: only a write-only attribute's name ends in _wo, and every one's does", meta.TypeName, a.path)
			case a.writeOnly && !a.sensitive:
				t.Errorf("%s attribute %q is write-only but not sensitive", meta.TypeName, a.path)
			case a.credential() && !a.writeOnly && !strings.HasSuffix(a.name, "_wo_version"):
				t.Errorf("%s attribute %q looks like a credential but is not write-only", meta.TypeName, a.path)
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

		for _, a := range actionAttributes("", aResp.Schema.Attributes) {
			checkAttributeName(t, meta.TypeName, a)

			if a.credential() {
				t.Errorf("action %s attribute %q looks like a credential; actions take none", meta.TypeName, a.path)
			}
		}
	}
}

// attribute is what TestSchemas checks of one attribute, at any depth.
type attribute struct {
	path, name           string
	typ                  attr.Type
	sensitive, writeOnly bool
}

func (a attribute) credential() bool {
	return credentialName.MatchString(a.name) && a.typ != types.BoolType && a.typ != types.Int64Type
}

func resourceAttributes(at string, attributes map[string]schema.Attribute, blocks map[string]schema.Block) []attribute {
	var out []attribute

	for name, a := range attributes {
		out = append(out, attribute{at + name, name, a.GetType(), a.IsSensitive(), a.IsWriteOnly()})

		switch n := a.(type) {
		case schema.SingleNestedAttribute:
			out = append(out, resourceAttributes(at+name+".", n.Attributes, nil)...)
		case schema.ListNestedAttribute:
			out = append(out, resourceAttributes(at+name+".", n.NestedObject.Attributes, nil)...)
		case schema.SetNestedAttribute:
			out = append(out, resourceAttributes(at+name+".", n.NestedObject.Attributes, nil)...)
		case schema.MapNestedAttribute:
			out = append(out, resourceAttributes(at+name+".", n.NestedObject.Attributes, nil)...)
		}
	}

	for name, b := range blocks {
		switch n := b.(type) {
		case schema.SingleNestedBlock:
			out = append(out, resourceAttributes(at+name+".", n.Attributes, n.Blocks)...)
		case schema.ListNestedBlock:
			out = append(out, resourceAttributes(at+name+".", n.NestedObject.Attributes, n.NestedObject.Blocks)...)
		case schema.SetNestedBlock:
			out = append(out, resourceAttributes(at+name+".", n.NestedObject.Attributes, n.NestedObject.Blocks)...)
		}
	}

	return out
}

func dataSourceAttributes(at string, attributes map[string]dsschema.Attribute) []attribute {
	var out []attribute

	for name, a := range attributes {
		out = append(out, attribute{at + name, name, a.GetType(), a.IsSensitive(), false})

		switch n := a.(type) {
		case dsschema.SingleNestedAttribute:
			out = append(out, dataSourceAttributes(at+name+".", n.Attributes)...)
		case dsschema.ListNestedAttribute:
			out = append(out, dataSourceAttributes(at+name+".", n.NestedObject.Attributes)...)
		case dsschema.SetNestedAttribute:
			out = append(out, dataSourceAttributes(at+name+".", n.NestedObject.Attributes)...)
		case dsschema.MapNestedAttribute:
			out = append(out, dataSourceAttributes(at+name+".", n.NestedObject.Attributes)...)
		}
	}

	return out
}

func actionAttributes(at string, attributes map[string]actionschema.Attribute) []attribute {
	var out []attribute

	for name, a := range attributes {
		out = append(out, attribute{at + name, name, a.GetType(), false, false})

		switch n := a.(type) {
		case actionschema.SingleNestedAttribute:
			out = append(out, actionAttributes(at+name+".", n.Attributes)...)
		case actionschema.ListNestedAttribute:
			out = append(out, actionAttributes(at+name+".", n.NestedObject.Attributes)...)
		case actionschema.SetNestedAttribute:
			out = append(out, actionAttributes(at+name+".", n.NestedObject.Attributes)...)
		case actionschema.MapNestedAttribute:
			out = append(out, actionAttributes(at+name+".", n.NestedObject.Attributes)...)
		}
	}

	return out
}

func checkTypeName(t *testing.T, name string) {
	t.Helper()

	if !typeName.MatchString(name) {
		t.Errorf("type %q is not synology_<snake_case>", name)
	}
}

// checkAttributeName holds the attribute glossary's mechanical part.
func checkAttributeName(t *testing.T, typeName string, a attribute) {
	t.Helper()

	want := ""

	switch {
	case switchName.MatchString(a.name):
		want = "a switch is named <x>_enabled"
	case a.name == "timezone":
		want = "a time zone is named time_zone"
	case momentName.MatchString(a.name) && a.typ == types.StringType && a.name != "start_time":
		want = "a moment is named <x>_at"
	}

	if want != "" && !slices.Contains(releasedNames[typeName], a.path) {
		t.Errorf("%s attribute %q: %s", typeName, a.path, want)
	}
}

func TestProviderConfigValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		block string
		want  string
	}{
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

	env := acctest.CheckedEnv(t, f)
	delete(env, provider.EnvPassword)
	env[provider.EnvPasswordFile] = file

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(env),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_groups" "all" {}`),
			Check:  resource.TestCheckResourceAttr("data.synology_groups.all", "groups.#", "3"),
		}},
	})
}

// The mode of the password file is the operator's business: one that others can
// read works like any other.
func TestPasswordFileReadableByOthers(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "dsm-password")
	if err := os.WriteFile(file, []byte("fake-password\n"), 0o644); err != nil { //nolint:gosec // The mode under test.
		t.Fatal(err)
	}

	if _, err := provider.ClientConfigFromEnv(mapEnv(map[string]string{provider.EnvPasswordFile: file}), "test"); err != nil {
		t.Error(err)
	}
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

func TestBooleanVariableMustParse(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAllowNASRebind, "maybe")),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `data "synology_groups" "all" {}`),
			ExpectError: regexp.MustCompile(`SYNOLOGY_ALLOW_NAS_REBIND="maybe"\s+is\s+not\s+a\s+boolean`),
		}},
	})
}

// allow_nas_rebind in the provider block wins over its variable, which is not
// even read.
func TestRebindInTheBlockWins(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(rebind bool) string {
		return strings.Replace(nasConfig(f, true, nasGroup), "= true\n}", "= "+strconv.FormatBool(rebind)+"\n}", 1)
	}

	run := func(variable string, steps ...resource.TestStep) {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAllowNASRebind, variable)),
			Steps:                    steps,
		})
	}

	run("maybe", resource.TestStep{Config: config(false)})

	run("true",
		resource.TestStep{Config: config(false)},
		// Another NAS behind the endpoint: the variable would rebind.
		resource.TestStep{PreConfig: serial(f, otherSerial), Config: config(false), PlanOnly: true, ExpectError: anotherNAS},
		resource.TestStep{PreConfig: serial(f, fakeSerial), Config: config(false), PlanOnly: true},
	)

	run("false",
		resource.TestStep{Config: config(false)},
		resource.TestStep{PreConfig: serial(f, otherSerial), Config: config(true)},
	)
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
			f.SetLoginCode(tc.loginCode)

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

// A create whose reply the network lost is not sent again: the provider finds
// the group in DSM and saves it tainted. An update whose reply was lost is
// settled by reading DSM.
func TestReplyLostOnTheNetwork(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	group := func(description string) string {
		return nasConfig(f, false, strings.Replace(nasGroup, `"tfacc-nas"`, `"tfacc-nas"`+"\n  description = "+strconv.Quote(description), 1))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { f.LoseReplyOnce("SYNO.Core.Group.create") },
				Config:    group("a"), ExpectError: regexp.MustCompile(`the\s+reply\s+was\s+lost`),
			},
			{Config: group("a")},
			{PreConfig: func() { f.LoseReplyOnce("SYNO.Core.Group.set") }, Config: group("b")},
			{Config: group("b"), PlanOnly: true},
		},
	})

	// The tainted group was replaced, so there are two creates and no third.
	if creates, sets := f.Calls("SYNO.Core.Group.create"), f.Calls("SYNO.Core.Group.set"); creates != 2 || sets != 1 {
		t.Errorf("%d creates and %d sets, want 2 and 1", creates, sets)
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

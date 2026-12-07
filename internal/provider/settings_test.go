package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A test-only settings resource, synology_test_settings, built from the kit's
// settings helpers the way a family builds one. Its setting group lives in a
// test API the fake serves: get answers the group, set stores the keys it is
// sent and keeps the others.

const testSettingsAPI = "SYNO.Test.Settings"

var (
	testSettingsGet = client.Method{API: testSettingsAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	// set writes changed keys only. alpha may name an object, so the guard
	// still wants it prefixed.
	testSettingsSet = client.Method{
		API: testSettingsAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
		Checks: []client.Check{{Param: "alpha", Is: client.IsName, Optional: true}},
	}
)

// testFamily holds the test-only resource and action.
func testFamily() kit.Family {
	return kit.Family{
		Resources: []func() resource.Resource{func() resource.Resource { return &testSettingsResource{} }},
		Actions: []func() action.Action{func() action.Action {
			return &probeAction{invoked: &atomic.Int32{}, client: &atomic.Int32{}, message: &atomic.Value{}}
		}},
	}
}

// settingsGroup is the fake's copy of the group.
type settingsGroup struct {
	mu     sync.Mutex
	values map[string]any
}

func (g *settingsGroup) get(key string) any {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.values[key]
}

func (g *settingsGroup) set(key string, v any) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.values[key] = v
}

// addSettingsAPI serves the test API on f with alpha "one", beta false and
// gamma 5.
func addSettingsAPI(f *dsmfake.Fake) *settingsGroup {
	g := &settingsGroup{values: map[string]any{"alpha": "one", "beta": false, "gamma": 5}}

	f.AddAPI(testSettingsAPI, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(_ *dsmfake.Fake, r dsmfake.Request) (any, int) {
			g.mu.Lock()
			defer g.mu.Unlock()

			switch r.Method {
			case "get":
				return maps.Clone(g.values), 0
			case "set":
				for key := range r.Form {
					switch key {
					case "api", "version", "method", "_sid":
						continue
					}

					var v any
					if err := json.Unmarshal([]byte(r.Form.Get(key)), &v); err != nil {
						return nil, 120
					}

					g.values[key] = v
				}

				return nil, 0
			default:
				return nil, 103
			}
		})

	return g
}

type testSettingsResource struct {
	data *kit.ProviderData
}

type testSettingsModel struct {
	ID    types.String `tfsdk:"id"`
	Alpha types.String `tfsdk:"alpha"`
	Beta  types.Bool   `tfsdk:"beta"`
	Gamma types.Int64  `tfsdk:"gamma"`
}

var (
	_ resource.ResourceWithConfigure   = (*testSettingsResource)(nil)
	_ resource.ResourceWithIdentity    = (*testSettingsResource)(nil)
	_ resource.ResourceWithImportState = (*testSettingsResource)(nil)
)

func (r *testSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_test_settings"
}

func (r *testSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A test setting group. " + kit.SettingsDescription("test"),
		Attributes: map[string]schema.Attribute{
			"id":    kit.SettingsIDAttribute("test"),
			"alpha": schema.StringAttribute{Description: "A name.", Optional: true, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}},
			"beta":  schema.BoolAttribute{Description: "A flag.", Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}},
			"gamma": schema.Int64Attribute{Description: "A number.", Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{kit.KeepUnset()}},
		},
	}
}

func (r *testSettingsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema("test")
}

func (r *testSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *testSettingsResource) read(ctx context.Context) (map[string]any, error) {
	var values map[string]any
	if err := r.data.Client.Call(ctx, testSettingsGet, client.Params{}, &values); err != nil {
		return nil, err
	}

	return values, nil
}

// configured maps the configuration's set values to the API's keys.
func configured(m testSettingsModel) map[string]any {
	out := map[string]any{}
	if !m.Alpha.IsNull() {
		out["alpha"] = m.Alpha.ValueString()
	}

	if !m.Beta.IsNull() {
		out["beta"] = m.Beta.ValueBool()
	}

	if !m.Gamma.IsNull() {
		out["gamma"] = m.Gamma.ValueInt64()
	}

	return out
}

func toModel(values map[string]any) testSettingsModel {
	m := testSettingsModel{ID: types.StringValue("test"), Alpha: types.StringNull(), Beta: types.BoolNull(), Gamma: types.Int64Null()}
	if v, ok := values["alpha"].(string); ok {
		m.Alpha = types.StringValue(v)
	}

	if v, ok := values["beta"].(bool); ok {
		m.Beta = types.BoolValue(v)
	}

	if v, ok := values["gamma"].(float64); ok {
		m.Gamma = types.Int64Value(int64(v))
	}

	return m
}

func (r *testSettingsResource) apply(ctx context.Context, config testSettingsModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	want := configured(config)
	c := r.data.Client

	values, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[map[string]any]{
		Kind:   "test settings",
		Budget: r.data.Budget(30 * time.Second),
		Lock:   func() func() { return dsm.Serialize(c, testSettingsAPI) },
		Read:   r.read,
		Write: func(ctx context.Context, current map[string]any) (bool, error) {
			write, changed := kit.MergeSettings(current, want, false)
			if !changed {
				return false, nil
			}

			return true, c.Call(ctx, testSettingsSet, client.Params(write), nil)
		},
		Shows: func(s map[string]any) bool { return kit.SettingsShow(s, want) },
	})
	if !ok {
		return
	}

	diags.Append(state.Set(ctx, toModel(values))...)
	kit.SetSettingsIdentity(ctx, identity, "test", diags)
}

func (r *testSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config testSettingsModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *testSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	values, err := r.read(ctx)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM test settings", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, toModel(values))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, "test", &resp.Diagnostics)
}

func (r *testSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config testSettingsModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *testSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *testSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, "test", req, resp)
}

func settingsConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "resource \"synology_test_settings\" \"test\" {\n"+body+"}\n")
}

func settingsFactories(f *dsmfake.Fake, extra ...string) map[string]func() (tfprotov6.ProviderServer, error) {
	return acctest.Factories(acctest.FakeEnv(f, extra...), provider.WithFamily(testFamily()))
}

// dsmHolds checks the fake's copy of the group.
func dsmHolds(g *settingsGroup, key string, want any) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := g.get(key); fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func sets(f *dsmfake.Fake, want int) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(testSettingsAPI + ".set"); got != want {
			return fmt.Errorf("%d set calls, want %d", got, want)
		}

		return nil
	}
}

func sentKeys(f *dsmfake.Fake, want ...string) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.LastKeys(testSettingsAPI + ".set"); !slices.Equal(got, want) {
			return fmt.Errorf("the last set sent %v, want %v", got, want)
		}

		return nil
	}
}

func TestSettingsLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	g := addSettingsAPI(f)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: settingsFactories(f),
		// Destroy leaves DSM as it is.
		CheckDestroy: tfresource.ComposeAggregateTestCheckFunc(dsmHolds(g, "beta", false), dsmHolds(g, "alpha", "two")),
		Steps: []tfresource.TestStep{
			{
				// Only the configured, changed key is sent; the rest show
				// what DSM has.
				Config: settingsConfig(f, "  alpha = \"two\"\n"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("synology_test_settings.test", "id", "test"),
					tfresource.TestCheckResourceAttr("synology_test_settings.test", "alpha", "two"),
					tfresource.TestCheckResourceAttr("synology_test_settings.test", "beta", "false"),
					tfresource.TestCheckResourceAttr("synology_test_settings.test", "gamma", "5"),
					dsmHolds(g, "alpha", "two"),
					sets(f, 1),
					sentKeys(f, "alpha"),
				),
			},
			{
				// A change in DSM to a setting the configuration leaves
				// unset shows in state and plans nothing.
				PreConfig: func() { g.set("beta", true) },
				Config:    settingsConfig(f, "  alpha = \"two\"\n"),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("synology_test_settings.test", "beta", "true"),
					sets(f, 1),
				),
			},
			{
				// Configuring it writes that key alone.
				Config: settingsConfig(f, "  alpha = \"two\"\n  beta = false\n"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("synology_test_settings.test", "beta", "false"),
					dsmHolds(g, "beta", false),
					sets(f, 2),
					sentKeys(f, "beta"),
				),
			},
			{
				// Unsetting a setting stops managing it: nothing changes.
				Config: settingsConfig(f, "  beta = false\n"),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("synology_test_settings.test", "alpha", "two"),
					dsmHolds(g, "alpha", "two"),
					sets(f, 2),
				),
			},
			{
				ResourceName:      "synology_test_settings.test",
				ImportState:       true,
				ImportStateId:     "test",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_test_settings.test",
				ImportState:     true,
				ImportStateKind: tfresource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  "synology_test_settings.test",
				ImportState:   true,
				ImportStateId: "smb",
				ExpectError:   regexp.MustCompile(`the\s+only\s+import\s+ID\s+is\s+"test";\s+got\s+"smb"`),
			},
		},
	})

	if n := f.Calls(testSettingsAPI + ".set"); n != 2 {
		t.Errorf("%d set calls in all; imports and destroy must write nothing", n)
	}
}

// A configuration that matches DSM writes nothing, on create too.
func TestSettingsCreateWithoutChange(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	addSettingsAPI(f)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: settingsFactories(f),
		Steps: []tfresource.TestStep{{
			Config: settingsConfig(f, "  alpha = \"one\"\n  gamma = 5\n"),
			Check:  sets(f, 0),
		}},
	})
}

func TestSettingsWriteFailures(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		inject func(f *dsmfake.Fake)
		want   string
		alpha  any
	}{
		// DSM acknowledges and never applies: the read-back gives up.
		"ignored": {func(f *dsmfake.Fake) { f.IgnoreOnce(testSettingsAPI + ".set") }, `DSM accepted the change, but did not show it`, "one"},
		// DSM refuses: read once, the write's error.
		"refused": {func(f *dsmfake.Fake) { f.FailOnce(testSettingsAPI+".set", 120) }, `Writing DSM test settings`, "one"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			g := addSettingsAPI(f)
			tc.inject(f)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: settingsFactories(f),
				Steps: []tfresource.TestStep{{
					Config:      settingsConfig(f, "  alpha = \"two\"\n"),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			if got := g.get("alpha"); got != tc.alpha {
				t.Errorf("DSM alpha = %v, want %v", got, tc.alpha)
			}

			if n := f.Calls(testSettingsAPI + ".set"); n != 1 {
				t.Errorf("%d set calls; a write is never sent twice", n)
			}
		})
	}
}

// A write whose reply is lost but which took effect is confirmed by reading,
// with a warning, and never sent again.
func TestSettingsLostReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	g := addSettingsAPI(f)
	f.FailAfterOnce(testSettingsAPI+".set", 100)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: settingsFactories(f),
		Steps: []tfresource.TestStep{{
			Config: settingsConfig(f, "  alpha = \"two\"\n"),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr("synology_test_settings.test", "alpha", "two"),
				dsmHolds(g, "alpha", "two"),
				sets(f, 1),
			),
		}},
	})
}

// An API that disappears, as when its package is removed, is an error on
// refresh; the resource stays in state.
func TestSettingsAPIRemoved(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	addSettingsAPI(f)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: settingsFactories(f),
		Steps: []tfresource.TestStep{
			{Config: settingsConfig(f, "  alpha = \"two\"\n")},
			{
				PreConfig:   func() { delete(f.APIs, testSettingsAPI) },
				Config:      settingsConfig(f, "  alpha = \"two\"\n"),
				ExpectError: regexp.MustCompile(`does\s+not\s+offer`),
			},
			{
				// Back again for the destroy.
				PreConfig: func() { addSettingsAPI(f) },
				Config:    settingsConfig(f, "  alpha = \"two\"\n"),
			},
		},
	})
}

// With the write guard on, a settings write needs SYNOLOGY_ACC_WRITE_SETTINGS,
// and its checks still run: a name it carries must have the prefix.
func TestSettingsWriteGuard(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		env   []string
		alpha string
		want  string
	}{
		"settings not allowed": {[]string{provider.EnvAccWritePrefix, acctest.Prefix}, "tfacc-x", `settings\s+writes\s+are\s+not\s+allowed`},
		"name without prefix":  {[]string{provider.EnvAccWritePrefix, acctest.Prefix, provider.EnvAccWriteSettings, "1"}, "production", `target\s+"production"\s+does\s+not\s+start\s+with\s+"tfacc-"`},
		"allowed":              {[]string{provider.EnvAccWritePrefix, acctest.Prefix, provider.EnvAccWriteSettings, "1"}, "tfacc-x", ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			g := addSettingsAPI(f)

			step := tfresource.TestStep{Config: settingsConfig(f, fmt.Sprintf("  alpha = %q\n", tc.alpha))}
			if tc.want != "" {
				step.ExpectError = regexp.MustCompile(tc.want)
			}

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: settingsFactories(f, tc.env...),
				Steps:                    []tfresource.TestStep{step},
			})

			wantSets, wantAlpha := 0, "one"
			if tc.want == "" {
				wantSets, wantAlpha = 1, tc.alpha
			}

			if n := f.Calls(testSettingsAPI + ".set"); n != wantSets || g.get("alpha") != wantAlpha {
				t.Errorf("%d set calls, DSM alpha %v; want %d, %s", n, g.get("alpha"), wantSets, wantAlpha)
			}
		})
	}
}

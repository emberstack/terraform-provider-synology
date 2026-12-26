package settingsgroup_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// The engine from plan to state, through a setting group only these tests
// have: get answers the group and its revision, set wants the revision back.

const (
	engineAPI = "SYNO.Test.Engine"
	engineRes = "synology_engine.test"
)

var (
	engineGet   = client.Method{API: engineAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	engineNames = client.Method{API: engineAPI, Name: "names", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	engineSet   = client.Method{API: engineAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}
)

// engineGroup is the fake's copy of the group. It keeps the password it was
// sent last, which get never answers.
type engineGroup struct {
	mu       sync.Mutex
	values   map[string]any
	password string
}

func (g *engineGroup) set(key string, v any) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.values[key] = v
}

func (g *engineGroup) holds(key string, want any) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		g.mu.Lock()
		defer g.mu.Unlock()

		if got := g.values[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM holds %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func (g *engineGroup) holdsPassword(want string) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		g.mu.Lock()
		defer g.mu.Unlock()

		if g.password != want {
			return fmt.Errorf("DSM does not hold the password it was to be sent")
		}

		return nil
	}
}

func (g *engineGroup) serve(_ *dsmfake.Fake, r dsmfake.Request) (any, int) {
	g.mu.Lock()
	defer g.mu.Unlock()

	switch r.Method {
	case "get":
		return maps.Clone(g.values), 0
	case "names":
		return map[string]any{"names": []string{"one", "two"}}, 0
	case "set":
		if r.Form.Get("revision") != fmt.Sprint(g.values["revision"]) {
			return nil, 120
		}

		for key := range r.Form {
			switch key {
			case "api", "version", "method", "_sid", "revision":
				continue
			}

			var v any
			if err := json.Unmarshal([]byte(r.Form.Get(key)), &v); err != nil {
				return nil, 120
			}

			if key == "password" {
				g.password, _ = v.(string)
				continue
			}

			g.values[key] = v
		}

		return nil, 0
	default:
		return nil, 103
	}
}

// engineDef refuses a limit above 100 in Check, and a changed label DSM does
// not list in Preflight.
func engineDef() settingsgroup.Def {
	return settingsgroup.Def{
		TypeName:    "engine",
		Group:       "engine",
		Kind:        "engine settings",
		Description: "A test-only setting group.",
		Lock:        engineAPI,
		Settings: []settingsgroup.Setting{
			{Name: "flag", Kind: settingsgroup.Bool, Description: "A bool."},
			{Name: "limit", Kind: settingsgroup.Int, Description: "An int."},
			{Name: "label", Kind: settingsgroup.String, Description: "A string."},
			{Name: "account", Kind: settingsgroup.String, Description: "Whose password it is."},
			{Name: "tags", Kind: settingsgroup.StringSet, Description: "A set of strings."},
			{Name: "days", Kind: settingsgroup.IntSet, Description: "A set of ints."},
		},
		Secrets: []settingsgroup.Secret{{Name: "password_wo", Description: "A password."}},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			var o dsm.Object
			if err := c.Call(ctx, engineGet, client.Params{}, &o); err != nil {
				return nil, err
			}

			var (
				tags []string
				days []int64
			)

			if err := json.Unmarshal(o["tags"], &tags); err != nil {
				return nil, err
			}

			if err := json.Unmarshal(o["days"], &days); err != nil {
				return nil, err
			}

			slices.Sort(tags)
			slices.Sort(days)

			v := settingsgroup.Values{"tags": tags, "days": days}
			settingsgroup.SetSnapshot(v, o.Int("revision"))
			settingsgroup.BoolValue(v, "flag", o.Bool("flag"))
			settingsgroup.IntValue(v, "limit", o.Int("limit"))
			settingsgroup.StringValue(v, "label", o.String("label"))
			settingsgroup.StringValue(v, "account", o.String("account"))

			return v, nil
		},
		Check: func(_, want settingsgroup.Values) error {
			if n := settingsgroup.IntOf(want, "limit"); n != nil && *n > 100 {
				return kit.Problemf("the limit is too high")
			}

			return nil
		},
		Preflight: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values) error {
			label := settingsgroup.StringOf(changed, "label")
			if label == nil {
				return nil
			}

			var reply struct {
				Names []string `json:"names"`
			}

			if err := c.Call(ctx, engineNames, client.Params{}, &reply); err != nil {
				return err
			}

			if !slices.Contains(reply.Names, *label) {
				return kit.Problemf("DSM lists no such label")
			}

			return nil
		},
		Send: func(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, secrets map[string]string) error {
			p := client.Params{"revision": settingsgroup.SnapshotOf[*int64](current)}
			for name, v := range changed {
				p[name] = v
			}

			if password, ok := secrets["password_wo"]; ok {
				p["password"] = password
			}

			return c.Call(ctx, engineSet, p, nil)
		},
	}
}

// engineProvider serves the engine's resource alone, on a client of its own.
type engineProvider struct{ data *kit.ProviderData }

func (p *engineProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "synology"
}

func (p *engineProvider) Schema(context.Context, provider.SchemaRequest, *provider.SchemaResponse) {}

func (p *engineProvider) Configure(_ context.Context, _ provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	resp.ResourceData = p.data
}

func (p *engineProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }

func (p *engineProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{func() resource.Resource { return settingsgroup.New(engineDef()) }}
}

// engine starts a fake with the group and returns it with the factories that
// serve the resource.
func engine(t *testing.T) (*dsmfake.Fake, *engineGroup, map[string]func() (tfprotov6.ProviderServer, error)) {
	t.Helper()

	f := dsmfake.New(t)
	g := &engineGroup{values: map[string]any{
		"flag": false, "limit": 5, "label": "one", "account": "", "tags": []string{}, "days": []int64{}, "revision": 7,
	}}

	f.AddAPI(engineAPI, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"}, g.serve)

	c, _ := dsmtest.FakeClient(t, f)
	p := &engineProvider{data: &kit.ProviderData{Client: c, ReadBackBudget: time.Second}}

	return f, g, map[string]func() (tfprotov6.ProviderServer, error){"synology": providerserver.NewProtocol6WithError(p)}
}

func engineConfig(lines ...string) string {
	return "resource \"synology_engine\" \"test\" {\n  " + strings.Join(lines, "\n  ") + "\n}\n"
}

func planned(checks ...plancheck.PlanCheck) tfresource.ConfigPlanChecks {
	return tfresource.ConfigPlanChecks{PreApply: checks}
}

// One setting of each kind and the secret: created, changed one at a time
// with only the change sent, imported, and left in DSM by the destroy.
func TestEngineLifecycle(t *testing.T) {
	t.Parallel()

	f, g, factories := engine(t)

	secret := func(value string, version int) string {
		return fmt.Sprintf("password_wo = %q\n  password_wo_version = %d", value, version)
	}
	sets := `tags = ["b", "a"]` + "\n  days = [3, 1]"

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             g.holds("flag", false),
		Steps: []tfresource.TestStep{
			{
				Config: engineConfig(`flag = true`, `account = "me"`, sets, secret("first", 1)),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(engineRes, "id", "engine"),
					tfresource.TestCheckResourceAttr(engineRes, "tags.#", "2"),
					tfresource.TestCheckResourceAttr(engineRes, "days.#", "2"),
					// Not configured: what DSM has.
					tfresource.TestCheckResourceAttr(engineRes, "limit", "5"),
					tfresource.TestCheckResourceAttr(engineRes, "label", "one"),
					tfresource.TestCheckResourceAttr(engineRes, "password_wo_version", "1"),
					tfresource.TestCheckNoResourceAttr(engineRes, "password_wo"),
					g.holds("flag", true), g.holds("tags", []string{"a", "b"}), g.holds("days", []int{1, 3}), g.holdsPassword("first"),
					acctest.FakeSent(f, engineAPI+".set", "account", "days", "flag", "password", "revision", "tags"),
				),
			},
			{
				// The same version sends no secret, whatever its value. What
				// the configuration leaves unset is unknown until the apply.
				Config: engineConfig(`flag = false`, `account = "me"`, sets, secret("ignored", 1)),
				ConfigPlanChecks: planned(
					plancheck.ExpectUnknownValue(engineRes, tfjsonpath.New("limit")),
					plancheck.ExpectUnknownValue(engineRes, tfjsonpath.New("label")),
				),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					g.holds("flag", false), g.holdsPassword("first"), acctest.FakeSent(f, engineAPI+".set", "flag", "revision")),
			},
			{
				Config:           engineConfig(`flag = false`, `account = "me"`, sets, secret("ignored", 1)),
				ConfigPlanChecks: planned(plancheck.ExpectEmptyPlan()),
			},
			{
				Config: engineConfig(`flag = false`, `account = "me"`, sets, secret("second", 2)),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(engineRes, "password_wo_version", "2"),
					g.holdsPassword("second"), acctest.FakeSent(f, engineAPI+".set", "password", "revision")),
			},
			{
				ResourceName: engineRes, ImportState: true, ImportStateId: "engine", ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"password_wo_version"},
			},
			{ResourceName: engineRes, ImportState: true, ImportStateId: "other", ExpectError: regexp.MustCompile(`only\s+import\s+ID\s+is\s+"engine"`)},
		},
	})
}

// A write Check or Preflight refuses is not sent. A create then saves
// nothing, and an update keeps the secret's version, so the next apply sends
// the secret.
func TestEngineRefusals(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		refused, allowed, message string
	}{
		"check":     {`limit = 101`, `limit = 100`, `the\s+limit\s+is\s+too\s+high`},
		"preflight": {`label = "three"`, `label = "two"`, `DSM\s+lists\s+no\s+such\s+label`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, g, factories := engine(t)
			set := engineAPI + ".set"
			message := regexp.MustCompile(`(?s)Writing\s+DSM\s+engine\s+settings.*` + tc.message)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []tfresource.TestStep{
					{Config: engineConfig(tc.refused), ExpectError: message},
					{
						Config:           engineConfig(`flag = true`),
						ConfigPlanChecks: planned(plancheck.ExpectResourceAction(engineRes, plancheck.ResourceActionCreate)),
						Check:            acctest.FakeCalls(f, set, 1),
					},
					{Config: engineConfig(tc.refused, `password_wo = "x"`, `password_wo_version = 1`), ExpectError: message},
					{
						Config:           engineConfig(tc.allowed, `password_wo = "x"`, `password_wo_version = 1`),
						ConfigPlanChecks: planned(plancheck.ExpectResourceAction(engineRes, plancheck.ResourceActionUpdate)),
						Check:            tfresource.ComposeAggregateTestCheckFunc(acctest.FakeCalls(f, set, 2), g.holdsPassword("x")),
					},
				},
			})
		})
	}
}

// With nothing to write, Preflight does not run and Check does: it judges
// the configuration.
func TestEngineNothingToWrite(t *testing.T) {
	t.Parallel()

	f, g, factories := engine(t)
	g.set("limit", 101)
	g.set("label", "three")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{Config: engineConfig(`limit = 101`), ExpectError: regexp.MustCompile(`the\s+limit\s+is\s+too\s+high`)},
			{
				Config: engineConfig(`label = "three"`),
				Check:  acctest.FakeCalls(f, engineAPI+".names", 0),
			},
		},
	})

	if n := f.Calls(engineAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; there was nothing to write", n)
	}
}

// A lost reply is settled by reading DSM: a setting shows there, a secret
// does not, so its version stays and the next apply sends it again. No write
// is repeated by itself.
func TestEngineLostReply(t *testing.T) {
	t.Parallel()

	f, g, factories := engine(t)
	set := engineAPI + ".set"
	lose := func() { f.LoseReplyOnce(set) }
	withSecret := engineConfig(`flag = false`, `password_wo = "x"`, `password_wo_version = 1`)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				PreConfig: lose,
				Config:    engineConfig(`flag = true`),
				Check:     tfresource.ComposeAggregateTestCheckFunc(g.holds("flag", true), acctest.FakeCalls(f, set, 1)),
			},
			{PreConfig: lose, Config: withSecret, ExpectError: regexp.MustCompile(`A write-only setting may not have changed`)},
			{
				Config: withSecret,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(engineRes, "password_wo_version", "1"),
					acctest.FakeCalls(f, set, 3), acctest.FakeSent(f, set, "password", "revision")),
			},
		},
	})
}

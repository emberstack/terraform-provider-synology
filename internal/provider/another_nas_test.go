package provider_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Resources are not tied to the unit they were created on: when the endpoint
// reaches a unit with another serial number or model (a Synology High
// Availability failover, a hardware replacement, a migration), they are read,
// changed and destroyed as before. The provider never asks DSM which NAS it is.
func TestAnotherNASBehindTheEndpoint(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	group := func(description string) string {
		return acctest.FakeConfig(f, "resource \"synology_group\" \"test\" {\n  name                = \"tfacc-unit\"\n  description         = "+
			strconv.Quote(description)+"\n  deletion_protection = false\n}\n")
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []tfresource.TestStep{
			{Config: group("a")},
			{PreConfig: func() { f.SetSystemInfo("serial", "0000OTHER000") }, Config: group("a"), PlanOnly: true},
			{Config: group("b")},
			{PreConfig: func() { f.SetSystemInfo("model", "DS1522+") }, Config: group("c")},
		},
	})

	if calls := f.Calls("SYNO.Core.System.info"); calls != 0 {
		t.Errorf("the provider asked DSM which NAS it is %d times", calls)
	}
}

// The protocol test below hands the provider private state that the testing
// framework cannot set, with a test-only resource that touches nothing on DSM.

type stateTestResource struct{}

type stateTestModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
	Note types.String `tfsdk:"note"`
}

func (stateTestResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_statetest"
}

func (stateTestResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{Attributes: map[string]schema.Attribute{
		"id":   schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"name": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
		"note": schema.StringAttribute{Optional: true},
	}}
}

func (stateTestResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"name": identityschema.StringAttribute{RequiredForImport: true},
	}}
}

func (stateTestResource) Configure(context.Context, resource.ConfigureRequest, *resource.ConfigureResponse) {
}

func (stateTestResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m stateTestModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	m.ID = m.Name
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}

func (stateTestResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m stateTestModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	m.ID = m.Name
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}

func (stateTestResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m stateTestModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}

func (stateTestResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (stateTestResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), req.ID)...)
}

// stateServer is one provider process, configured for a fake DSM.
type stateServer struct {
	t   *testing.T
	srv tfprotov6.ProviderServer
	typ tftypes.Object
}

const stateTestType = "synology_statetest"

func newStateServer(t *testing.T, f *dsmfake.Fake) *stateServer {
	t.Helper()

	ctx := context.Background()
	env := acctest.FakeEnv(f)
	family := kit.Family{Resources: []func() resource.Resource{func() resource.Resource { return stateTestResource{} }}}

	srv, err := providerserver.NewProtocol6WithError(provider.New("test",
		provider.WithEnv(func(n string) (string, bool) { v, ok := env[n]; return v, ok }),
		provider.WithReadBackBudget(time.Second), provider.WithFamily(family))())()
	if err != nil {
		t.Fatal(err)
	}

	schemas, err := srv.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}

	providerType := schemas.Provider.ValueType().(tftypes.Object)
	s := &stateServer{t: t, srv: srv, typ: schemas.ResourceSchemas[stateTestType].ValueType().(tftypes.Object)}

	config := s.value(providerType, map[string]tftypes.Value{
		"endpoint":             tftypes.NewValue(tftypes.String, f.URL()),
		"insecure_skip_verify": tftypes.NewValue(tftypes.Bool, true),
	})

	resp, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{TerraformVersion: "1.17.1", Config: config})
	if err != nil {
		t.Fatal(err)
	}

	s.quiet("configure", resp.Diagnostics)

	return s
}

// value is an object of typ with values, null where values has none; nil
// values make the whole object null.
func (s *stateServer) value(typ tftypes.Object, values map[string]tftypes.Value) *tfprotov6.DynamicValue {
	s.t.Helper()

	v := tftypes.NewValue(typ, nil)

	if values != nil {
		all := map[string]tftypes.Value{}
		for k, at := range typ.AttributeTypes {
			all[k] = tftypes.NewValue(at, nil)
			if set, ok := values[k]; ok {
				all[k] = set
			}
		}

		v = tftypes.NewValue(typ, all)
	}

	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		s.t.Fatal(err)
	}

	return &dv
}

// object is the test resource named name with note: its configuration, or its
// state when id is set (tftypes.UnknownValue for an id not known yet).
func (s *stateServer) object(name, note string, id any) *tfprotov6.DynamicValue {
	values := map[string]tftypes.Value{"name": tftypes.NewValue(tftypes.String, name)}
	if note != "" {
		values["note"] = tftypes.NewValue(tftypes.String, note)
	}

	if id != nil {
		values["id"] = tftypes.NewValue(tftypes.String, id)
	}

	return s.value(s.typ, values)
}

// quiet fails the test when an operation said anything, a warning included.
func (s *stateServer) quiet(what string, diags []*tfprotov6.Diagnostic) {
	s.t.Helper()

	for _, d := range diags {
		s.t.Fatalf("%s: %s: %s", what, d.Summary, d.Detail)
	}
}

// State that a release with the NAS binding wrote keeps a digest of one unit's
// model and serial number in private state. The binding is gone, so the key is
// ignored: such a resource is read, planned, updated and destroyed through an
// endpoint that reaches another unit, without a diagnostic.
func TestReleasedNASBindingIsIgnored(t *testing.T) {
	t.Parallel()

	// As v0.6.0 wrote it, for the model and serial number the fake starts with.
	const released = `{"v":1,"nas":"1d1c9d5b389b8d75d5952e79cab6df02e19913ed2c678e6ffdc38f92eaa4c5a0"}`

	ctx := context.Background()
	f := dsmfake.New(t)
	s := newStateServer(t, f)
	null := s.value(s.typ, nil)

	plan, err := s.srv.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: stateTestType, PriorState: null, ProposedNewState: s.object("tfacc-a", "", tftypes.UnknownValue), Config: s.object("tfacc-a", "", nil),
	})
	if err != nil {
		t.Fatal(err)
	}

	s.quiet("plan create", plan.Diagnostics)

	made, err := s.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: stateTestType, PriorState: null, PlannedState: plan.PlannedState, Config: s.object("tfacc-a", "", nil),
		PlannedPrivate: plan.PlannedPrivate, PlannedIdentity: plan.PlannedIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}

	s.quiet("create", made.Diagnostics)

	private, err := json.Marshal(map[string][]byte{"synology_nas": []byte(released)})
	if err != nil {
		t.Fatal(err)
	}

	// A new run reaches another unit.
	f.SetSystemInfo("serial", "0000OTHER000")
	s = newStateServer(t, f)

	read, err := s.srv.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
		TypeName: stateTestType, CurrentState: made.NewState, Private: private, CurrentIdentity: made.NewIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}

	s.quiet("read", read.Diagnostics)

	change, err := s.srv.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: stateTestType, PriorState: read.NewState, ProposedNewState: s.object("tfacc-a", "x", "tfacc-a"),
		Config: s.object("tfacc-a", "x", nil), PriorPrivate: private, PriorIdentity: made.NewIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}

	s.quiet("plan update", change.Diagnostics)

	updated, err := s.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: stateTestType, PriorState: read.NewState, PlannedState: change.PlannedState, Config: s.object("tfacc-a", "x", nil),
		PlannedPrivate: private, PlannedIdentity: made.NewIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}

	s.quiet("update", updated.Diagnostics)

	gone, err := s.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: stateTestType, PriorState: updated.NewState, PlannedState: null, Config: null,
		PlannedPrivate: private, PlannedIdentity: made.NewIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}

	s.quiet("delete", gone.Diagnostics)

	if calls := f.Calls("SYNO.Core.System.info"); calls != 0 {
		t.Errorf("the provider asked DSM which NAS it is %d times", calls)
	}
}

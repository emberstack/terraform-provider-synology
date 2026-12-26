package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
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

// The fake reports this model and serial number until a test changes them.
const (
	fakeModel   = "DS923+"
	fakeSerial  = "0000FAKE0000"
	otherSerial = "0000OTHER000"
)

var anotherNAS = regexp.MustCompile(`Resource belongs to another NAS`)

func TestEveryResourceBindable(t *testing.T) {
	t.Parallel()

	for _, fam := range provider.Families() {
		for _, f := range fam.Resources {
			if err := kit.Bindable(f()); err != nil {
				t.Error(err)
			}
		}
	}
}

// nasConfig is body with a provider block for f, rebinding when rebind is set.
func nasConfig(f *dsmfake.Fake, rebind bool, body string) string {
	extra := ""
	if rebind {
		extra = "\n  allow_nas_rebind     = true"
	}

	return fmt.Sprintf(`
provider "synology" {
  endpoint             = %q
  insecure_skip_verify = true%s
}
%s`, f.URL(), extra, body)
}

const nasGroup = `
resource "synology_group" "test" {
  name                = "tfacc-nas"
  deletion_protection = false
}
`

func serial(f *dsmfake.Fake, s string) func() {
	return func() { f.SetSystemInfo("serial", s) }
}

func TestNASBinding(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []tfresource.TestStep{
			{Config: nasConfig(f, false, nasGroup)},
			// Another NAS behind the endpoint: refused, nothing read.
			{PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, nasGroup), PlanOnly: true, ExpectError: anotherNAS},
			// Another model with the same serial number is another NAS too.
			{
				PreConfig: func() { f.SetSystemInfo("serial", fakeSerial); f.SetSystemInfo("model", "DS1522+") },
				Config:    nasConfig(f, false, nasGroup), PlanOnly: true, ExpectError: anotherNAS,
			},
			{PreConfig: func() { f.SetSystemInfo("model", fakeModel) }, Config: nasConfig(f, false, nasGroup), PlanOnly: true},
			// The opt-in rebinds the resource to the NAS reached now.
			{PreConfig: serial(f, otherSerial), Config: nasConfig(f, true, nasGroup)},
			{Config: nasConfig(f, false, nasGroup), PlanOnly: true},
			{PreConfig: serial(f, fakeSerial), Config: nasConfig(f, false, nasGroup), PlanOnly: true, ExpectError: anotherNAS},
			// Back to the NAS it is bound to, so destroy works.
			{PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, nasGroup), PlanOnly: true},
		},
	})
}

func TestNASBindingImport(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	imported := `
import {
  to = synology_group.test
  id = "tfacc-nas"
}
` + nasGroup

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []tfresource.TestStep{
			{Config: nasConfig(f, false, nasGroup)},
			{Config: nasConfig(f, false, `
removed {
  from = synology_group.test
  lifecycle {
    destroy = false
  }
}
`)},
			// An import binds to the NAS it reads from.
			{PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, imported)},
			{PreConfig: serial(f, fakeSerial), Config: nasConfig(f, false, nasGroup), PlanOnly: true, ExpectError: anotherNAS},
			{PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, nasGroup), PlanOnly: true},
		},
	})
}

// State from before the binding existed is bound on first use.
func TestNASBindingUnbound(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	tfresource.UnitTest(t, tfresource.TestCase{
		Steps: []tfresource.TestStep{
			{
				ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f), provider.WithoutNASBinding()),
				Config:                   nasConfig(f, false, nasGroup),
			},
			// Unbound: no refusal, and the refresh binds it to this NAS.
			{ProtoV6ProviderFactories: acctest.FakeFactories(f), PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, nasGroup)},
			{
				ProtoV6ProviderFactories: acctest.FakeFactories(f), PreConfig: serial(f, fakeSerial),
				Config: nasConfig(f, false, nasGroup), PlanOnly: true, ExpectError: anotherNAS,
			},
			{ProtoV6ProviderFactories: acctest.FakeFactories(f), PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, nasGroup), PlanOnly: true},
		},
	})
}

// The plan, update and delete checks run without a refresh, which the testing
// framework always makes, so this test talks to the provider through the
// protocol, with a test-only resource that touches nothing on DSM.

type nasTestResource struct{}

type nasTestModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
	Note types.String `tfsdk:"note"`
}

func (nasTestResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nastest"
}

func (nasTestResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{Attributes: map[string]schema.Attribute{
		"id":   schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"name": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
		"note": schema.StringAttribute{Optional: true},
	}}
}

func (nasTestResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"name": identityschema.StringAttribute{RequiredForImport: true},
	}}
}

func (nasTestResource) Configure(context.Context, resource.ConfigureRequest, *resource.ConfigureResponse) {
}

func (nasTestResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m nasTestModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	m.ID = m.Name
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}

func (nasTestResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m nasTestModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	m.ID = m.Name
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}

func (nasTestResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m nasTestModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}

func (nasTestResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (nasTestResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), req.ID)...)
}

// nasServer is one provider process, configured for f.
type nasServer struct {
	t    *testing.T
	srv  tfprotov6.ProviderServer
	typ  tftypes.Object
	name string
}

func newNASServer(t *testing.T, f *dsmfake.Fake, rebind bool) *nasServer {
	t.Helper()

	ctx := context.Background()
	env := acctest.FakeEnv(f)
	family := kit.Family{Resources: []func() resource.Resource{func() resource.Resource { return nasTestResource{} }}}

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
	config := map[string]tftypes.Value{
		"endpoint":             tftypes.NewValue(tftypes.String, f.URL()),
		"insecure_skip_verify": tftypes.NewValue(tftypes.Bool, true),
	}

	if rebind {
		config["allow_nas_rebind"] = tftypes.NewValue(tftypes.Bool, true)
	}

	dv := dynamic(t, providerType, object(providerType, config))

	resp, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{TerraformVersion: "1.17.1", Config: &dv})
	if err != nil {
		t.Fatal(err)
	}

	noErrors(t, "configure", resp.Diagnostics)

	return &nasServer{
		t: t, srv: srv, name: "synology_nastest",
		typ: schemas.ResourceSchemas["synology_nastest"].ValueType().(tftypes.Object),
	}
}

// object is an object of typ with values, null where values has none.
func object(typ tftypes.Object, values map[string]tftypes.Value) tftypes.Value {
	all := map[string]tftypes.Value{}
	for k, at := range typ.AttributeTypes {
		all[k] = tftypes.NewValue(at, nil)
		if v, ok := values[k]; ok {
			all[k] = v
		}
	}

	return tftypes.NewValue(typ, all)
}

func dynamic(t *testing.T, typ tftypes.Type, v tftypes.Value) tfprotov6.DynamicValue {
	t.Helper()

	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		t.Fatal(err)
	}

	return dv
}

// state is the resource's state value: id and name name, and note.
func (s *nasServer) state(name, note string, unknownID bool) *tfprotov6.DynamicValue {
	id := tftypes.NewValue(tftypes.String, name)
	if unknownID {
		id = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	}

	values := map[string]tftypes.Value{"id": id, "name": tftypes.NewValue(tftypes.String, name)}
	if note != "" {
		values["note"] = tftypes.NewValue(tftypes.String, note)
	}

	dv := dynamic(s.t, s.typ, object(s.typ, values))

	return &dv
}

func (s *nasServer) config(name, note string) *tfprotov6.DynamicValue {
	values := map[string]tftypes.Value{"name": tftypes.NewValue(tftypes.String, name)}
	if note != "" {
		values["note"] = tftypes.NewValue(tftypes.String, note)
	}

	dv := dynamic(s.t, s.typ, object(s.typ, values))

	return &dv
}

func (s *nasServer) null() *tfprotov6.DynamicValue {
	dv := dynamic(s.t, s.typ, tftypes.NewValue(s.typ, nil))
	return &dv
}

// created is a resource as the provider saved it.
type created struct {
	state    *tfprotov6.DynamicValue
	private  []byte
	identity *tfprotov6.ResourceIdentityData
}

// planCreate plans creating the resource name.
func (s *nasServer) planCreate(name string) *tfprotov6.PlanResourceChangeResponse {
	plan, err := s.srv.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: s.name, PriorState: s.null(), ProposedNewState: s.state(name, "", true), Config: s.config(name, ""),
	})
	if err != nil {
		s.t.Fatal(err)
	}

	return plan
}

func (s *nasServer) create(name string) (created, []*tfprotov6.Diagnostic) {
	ctx := context.Background()

	plan := s.planCreate(name)
	noErrors(s.t, "plan create", plan.Diagnostics)

	apply, err := s.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: s.name, PriorState: s.null(), PlannedState: plan.PlannedState, Config: s.config(name, ""),
		PlannedPrivate: plan.PlannedPrivate, PlannedIdentity: plan.PlannedIdentity,
	})
	if err != nil {
		s.t.Fatal(err)
	}

	return created{state: apply.NewState, private: apply.Private, identity: apply.NewIdentity}, apply.Diagnostics
}

// binding is the NAS digest private holds, or "".
func binding(t *testing.T, private []byte) string {
	t.Helper()

	if len(private) == 0 {
		return ""
	}

	var keys map[string][]byte
	if err := json.Unmarshal(private, &keys); err != nil {
		t.Fatalf("private state: %v", err)
	}

	raw, ok := keys["synology_nas"]
	if !ok {
		return ""
	}

	var b struct {
		V   int    `json:"v"`
		NAS string `json:"nas"`
	}
	if err := json.Unmarshal(raw, &b); err != nil || b.V != 1 {
		t.Fatalf("binding %s: %v", raw, err)
	}

	return b.NAS
}

func noErrors(t *testing.T, what string, diags []*tfprotov6.Diagnostic) {
	t.Helper()

	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", what, d.Summary, d.Detail)
		}
	}
}

// only reports whether diags hold exactly one diagnostic, of severity sev,
// whose summary contains summary.
func only(diags []*tfprotov6.Diagnostic, sev tfprotov6.DiagnosticSeverity, summary string) bool {
	return len(diags) == 1 && diags[0].Severity == sev && strings.Contains(diags[0].Summary, summary)
}

func sameValue(t *testing.T, typ tftypes.Type, got, want *tfprotov6.DynamicValue) bool {
	t.Helper()

	if got == nil || want == nil {
		return got == want
	}

	g, err := got.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}

	w, err := want.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}

	return g.Equal(w)
}

func TestNASBindingProtocol(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := dsmfake.New(t)
	here, there := kit.NASDigest(fakeModel, fakeSerial), kit.NASDigest(fakeModel, otherSerial)

	r, diags := newNASServer(t, f, false).create("tfacc-a")
	noErrors(t, "create", diags)

	if got := binding(t, r.private); got != here {
		t.Fatalf("created bound to %q, want %q", got, here)
	}

	// A new run reaches another NAS.
	f.SetSystemInfo("serial", otherSerial)
	other := newNASServer(t, f, false)

	t.Run("plan without refresh", func(t *testing.T) {
		resp, err := other.srv.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: other.name, PriorState: r.state, ProposedNewState: other.state("tfacc-a", "x", false),
			Config: other.config("tfacc-a", "x"), PriorPrivate: r.private, PriorIdentity: r.identity,
		})
		if err != nil || !only(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "belongs to another NAS") {
			t.Fatalf("plan: %v, %v", err, resp.Diagnostics)
		}
	})

	t.Run("update", func(t *testing.T) {
		resp, err := other.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: other.name, PriorState: r.state, PlannedState: other.state("tfacc-a", "x", false),
			Config: other.config("tfacc-a", "x"), PlannedPrivate: r.private, PlannedIdentity: r.identity,
		})
		if err != nil || !only(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "belongs to another NAS") {
			t.Fatalf("update: %v, %v", err, resp.Diagnostics)
		}

		if !sameValue(t, other.typ, resp.NewState, r.state) {
			t.Error("a refused update did not keep the prior state")
		}
	})

	t.Run("delete", func(t *testing.T) {
		resp, err := other.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: other.name, PriorState: r.state, PlannedState: other.null(), Config: other.null(),
			PlannedPrivate: r.private, PlannedIdentity: r.identity,
		})
		if err != nil || !only(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "belongs to another NAS") {
			t.Fatalf("delete: %v, %v", err, resp.Diagnostics)
		}

		if !sameValue(t, other.typ, resp.NewState, r.state) {
			t.Error("a refused delete did not keep the state")
		}
	})

	t.Run("read", func(t *testing.T) {
		resp, err := other.srv.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
			TypeName: other.name, CurrentState: r.state, Private: r.private, CurrentIdentity: r.identity,
		})
		if err != nil || !only(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "belongs to another NAS") {
			t.Fatalf("read: %v, %v", err, resp.Diagnostics)
		}

		if got := binding(t, resp.Private); got != here {
			t.Errorf("a refused read changed the binding to %q", got)
		}
	})

	t.Run("read unbound", func(t *testing.T) {
		resp, err := other.srv.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
			TypeName: other.name, CurrentState: r.state, CurrentIdentity: r.identity,
		})
		if err != nil || len(resp.Diagnostics) != 0 {
			t.Fatalf("read: %v, %v", err, resp.Diagnostics)
		}

		if got := binding(t, resp.Private); got != there {
			t.Errorf("unbound state read bound to %q, want %q", got, there)
		}
	})

	t.Run("rebind", func(t *testing.T) {
		rebind := newNASServer(t, f, true)

		plan, err := rebind.srv.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: rebind.name, PriorState: r.state, ProposedNewState: rebind.state("tfacc-a", "x", false),
			Config: rebind.config("tfacc-a", "x"), PriorPrivate: r.private, PriorIdentity: r.identity,
		})
		if err != nil || !only(plan.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "bound to another NAS") {
			t.Fatalf("plan: %v, %v", err, plan.Diagnostics)
		}

		if got := binding(t, plan.PlannedPrivate); got != there {
			t.Fatalf("planned binding %q, want %q", got, there)
		}

		apply, err := rebind.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: rebind.name, PriorState: r.state, PlannedState: plan.PlannedState, Config: rebind.config("tfacc-a", "x"),
			PlannedPrivate: plan.PlannedPrivate, PlannedIdentity: plan.PlannedIdentity,
		})
		if err != nil || len(apply.Diagnostics) != 0 {
			t.Fatalf("apply: %v, %v", err, apply.Diagnostics)
		}

		if got := binding(t, apply.Private); got != there {
			t.Errorf("updated bound to %q, want %q", got, there)
		}
	})

	t.Run("import", func(t *testing.T) {
		resp, err := other.srv.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{TypeName: other.name, ID: "tfacc-b"})
		if err != nil || len(resp.Diagnostics) != 0 || len(resp.ImportedResources) != 1 {
			t.Fatalf("import: %v, %v", err, resp.Diagnostics)
		}

		if got := binding(t, resp.ImportedResources[0].Private); got != there {
			t.Errorf("imported bound to %q, want %q", got, there)
		}
	})
}

// Without a serial number the provider cannot tell the NAS, and plans no
// create; a failed lookup is tried again on the next operation.
// A binding is read as released versions wrote it, byte for byte: a refresh on
// its NAS says nothing and leaves it alone, and another NAS is refused.
func TestNASBindingAsReleased(t *testing.T) {
	t.Parallel()

	// The digest of fakeModel and fakeSerial.
	const released = `{"v":1,"nas":"1d1c9d5b389b8d75d5952e79cab6df02e19913ed2c678e6ffdc38f92eaa4c5a0"}`

	f := dsmfake.New(t)

	r, diags := newNASServer(t, f, false).create("tfacc-a")
	noErrors(t, "create", diags)

	private, err := json.Marshal(map[string][]byte{"synology_nas": []byte(released)})
	if err != nil {
		t.Fatal(err)
	}

	read := func() *tfprotov6.ReadResourceResponse {
		s := newNASServer(t, f, false)

		resp, err := s.srv.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
			TypeName: s.name, CurrentState: r.state, Private: private, CurrentIdentity: r.identity,
		})
		if err != nil {
			t.Fatal(err)
		}

		return resp
	}

	resp := read()
	if len(resp.Diagnostics) != 0 {
		t.Errorf("a read on the same NAS says %v", resp.Diagnostics)
	}

	var kept map[string][]byte
	if err := json.Unmarshal(resp.Private, &kept); err != nil || string(kept["synology_nas"]) != released {
		t.Errorf("the binding is now %s, %v; want it unchanged", kept["synology_nas"], err)
	}

	f.SetSystemInfo("serial", otherSerial)

	if diags := read().Diagnostics; !only(diags, tfprotov6.DiagnosticSeverityError, "belongs to another NAS") {
		t.Errorf("a read on another NAS says %v", diags)
	}
}

func TestNASBindingNoSerial(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetSystemInfo("serial", nil)
	s := newNASServer(t, f, false)

	if diags := s.planCreate("tfacc-a").Diagnostics; !only(diags, tfprotov6.DiagnosticSeverityError, "Cannot tell which NAS") {
		t.Fatalf("plan without a serial: %v", diags)
	}

	f.SetSystemInfo("serial", fakeSerial)

	r, diags := s.create("tfacc-a")
	noErrors(t, "create", diags)

	if got := binding(t, r.private); got != kit.NASDigest(fakeModel, fakeSerial) {
		t.Errorf("bound to %q", got)
	}
}

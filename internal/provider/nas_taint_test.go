package provider_test

// The NAS binding of tainted objects, and of a DSM without a serial number.

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A create that saves state and fails is recorded as tainted. Terraform keeps
// its private state (a refreshing plan on another NAS is refused, see
// TestNASBindingTaintedRefresh), but plans a tainted object as a create: null
// prior state and no prior private state. So a plan without refresh (the
// testing framework's "non-refresh plan", terraform plan -refresh=false) on
// another NAS plans the replacement with no refusal: a documented limit. The
// refreshing plan that follows is refused. Here a group whose create reply
// was lost.
func TestNASBindingTaintedGroup(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []tfresource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.Group.create", 100) },
				Config:      nasConfig(f, false, nasGroup),
				ExpectError: regexp.MustCompile(`reply was lost`),
			},
			// The endpoint now reaches another NAS. The non-refresh plan
			// plans the replacement; the refreshing plan is refused.
			{PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, nasGroup), PlanOnly: true, ExpectNonEmptyPlan: true, ExpectError: anotherNAS},
			// Back on its own NAS, the tainted group is replaced.
			{PreConfig: serial(f, fakeSerial), Config: nasConfig(f, false, nasGroup)},
		},
	})
}

// The same with a test-only resource, refreshing: the binding of the tainted
// object is kept and Read refuses it; only a plan without refresh misses it.
type taintResource struct{}

type taintModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

func (taintResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nastaint"
}

func (taintResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{Attributes: map[string]schema.Attribute{
		"id":   schema.StringAttribute{Computed: true},
		"name": schema.StringAttribute{Required: true},
	}}
}

func (taintResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"name": identityschema.StringAttribute{RequiredForImport: true},
	}}
}

func (taintResource) Configure(context.Context, resource.ConfigureRequest, *resource.ConfigureResponse) {
}

func (taintResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m taintModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	m.ID = m.Name
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)

	if strings.HasSuffix(m.Name.ValueString(), "-fail") {
		resp.Diagnostics.AddError("test: create failed after saving state", "saved as tainted")
	}
}

func (taintResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m taintModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}

func (taintResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m taintModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (taintResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (taintResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}

func taintFactories(f *dsmfake.Fake) map[string]func() (tfprotov6.ProviderServer, error) {
	family := kit.Family{Resources: []func() resource.Resource{func() resource.Resource { return taintResource{} }}}
	return acctest.Factories(acctest.FakeEnv(f), provider.WithFamily(family))
}

func TestNASBindingTaintedRefresh(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"tfacc-ok", "tfacc-fail"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			body := `
resource "synology_nastaint" "t" {
  name = "` + name + `"
}
`

			first := tfresource.TestStep{Config: nasConfig(f, false, body)}
			if strings.HasSuffix(name, "-fail") {
				first.ExpectError = regexp.MustCompile(`create failed after saving state`)
			}

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: taintFactories(f),
				Steps: []tfresource.TestStep{
					first,
					// Another NAS behind the endpoint: the refresh refuses it.
					{PreConfig: serial(f, otherSerial), Config: nasConfig(f, false, body), ExpectError: anotherNAS},
					{PreConfig: serial(f, fakeSerial), Config: nasConfig(f, false, `
removed {
  from = synology_nastaint.t
  lifecycle {
    destroy = false
  }
}
`)},
				},
			})
		})
	}
}

// Without a serial number the error says so, at plan time, and is not
// reported as a provider bug.
func TestNASBindingNoSerialDetail(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetSystemInfo("serial", nil)
	s := newNASServer(t, f, false)

	diags := s.planCreate("tfacc-a").Diagnostics
	if len(diags) != 1 {
		t.Fatalf("diagnostics: %v", diags)
	}

	if d := diags[0]; !strings.Contains(d.Detail, "serial number") || strings.Contains(d.Detail, "provider bug") {
		t.Errorf("detail %q does not name the missing serial number, or calls it a provider bug", d.Detail)
	}
}

// A plan that creates an object carries the NAS it was made on. The
// replacement of a tainted object is planned as a create, and its Delete of
// the tainted object reads the binding from that plan: the apply of a saved
// plan through an endpoint that reaches another NAS refuses it.
func TestNASBindingSavedCreatePlanCarriesTheNAS(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := dsmfake.New(t)
	s := newNASServer(t, f, false)

	r, diags := s.create("tfacc-a")
	noErrors(t, "create", diags)

	// The replacement, planned and saved on this NAS.
	plan := s.planCreate("tfacc-a")
	noErrors(t, "plan", plan.Diagnostics)

	if got := binding(t, plan.PlannedPrivate); got != kit.NASDigest(fakeModel, fakeSerial) {
		t.Fatalf("the create plan is bound to %q", got)
	}

	// Applied by a new run that reaches another NAS: the tainted object's
	// Delete is refused.
	f.SetSystemInfo("serial", otherSerial)
	other := newNASServer(t, f, false)

	resp, err := other.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: other.name, PriorState: r.state, PlannedState: other.null(), Config: other.config("tfacc-a", ""),
		PlannedPrivate: plan.PlannedPrivate,
	})
	if err != nil || !only(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "belongs to another NAS") {
		t.Fatalf("delete on another NAS: %v, %v", err, resp.Diagnostics)
	}
}

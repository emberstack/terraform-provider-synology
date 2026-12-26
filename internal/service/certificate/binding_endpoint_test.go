package certificate_test

import (
	"context"
	"net/url"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// endpointPlanner plans synology_certificate_service_binding changes through
// the provider's protocol server, configured for the fake f, so that a test
// sees every diagnostic of the plan, warnings included.
type endpointPlanner struct {
	t   *testing.T
	srv tfprotov6.ProviderServer
	typ tftypes.Object
}

const bindingType = "synology_certificate_service_binding"

func newEndpointPlanner(t *testing.T, f *dsmfake.Fake) *endpointPlanner {
	t.Helper()

	ctx := context.Background()

	srv, err := acctest.FakeFactories(f)[provider.TypeName]()
	if err != nil {
		t.Fatal(err)
	}

	schemas, err := srv.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}

	p := &endpointPlanner{t: t, srv: srv, typ: schemas.ResourceSchemas[bindingType].ValueType().(tftypes.Object)}

	providerType := schemas.Provider.ValueType().(tftypes.Object)
	config := p.dynamic(providerType, object(providerType, map[string]tftypes.Value{
		"endpoint":             tftypes.NewValue(tftypes.String, f.URL()),
		"insecure_skip_verify": tftypes.NewValue(tftypes.Bool, true),
	}))

	resp, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{TerraformVersion: "1.17.1", Config: config})
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("configure: %s: %s", d.Summary, d.Detail)
		}
	}

	return p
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

func (p *endpointPlanner) dynamic(typ tftypes.Type, v tftypes.Value) *tfprotov6.DynamicValue {
	p.t.Helper()

	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		p.t.Fatal(err)
	}

	return &dv
}

// binding is a binding value: certID is a certificate id, or nil for
// one still unknown; with saved, the attributes a saved binding has.
func (p *endpointPlanner) binding(service string, certID any, saved bool, displayName string) *tfprotov6.DynamicValue {
	values := map[string]tftypes.Value{
		"subscriber":     tftypes.NewValue(tftypes.String, reverseProxy),
		"service":        tftypes.NewValue(tftypes.String, service),
		"certificate_id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	}

	if certID != nil {
		values["certificate_id"] = tftypes.NewValue(tftypes.String, certID)
	}

	if saved {
		values["id"] = tftypes.NewValue(tftypes.String, reverseProxy+"/"+service)
		values["restore_on_destroy"] = tftypes.NewValue(tftypes.Bool, true)
		values["original_certificate_id"] = tftypes.NewValue(tftypes.String, dsmfake.DefaultCertificateID)
		values["display_name"] = tftypes.NewValue(tftypes.String, displayName)
	}

	return p.dynamic(p.typ, object(p.typ, values))
}

func (p *endpointPlanner) null() *tfprotov6.DynamicValue {
	return p.dynamic(p.typ, tftypes.NewValue(p.typ, nil))
}

// plan plans prior to proposed (config is the configuration) and returns the
// summaries of its warnings, failing on an error.
func (p *endpointPlanner) plan(prior, proposed, config *tfprotov6.DynamicValue) []string {
	p.t.Helper()

	resp, err := p.srv.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: bindingType, PriorState: prior, ProposedNewState: proposed, Config: config,
	})
	if err != nil {
		p.t.Fatal(err)
	}

	var warnings []string

	for _, d := range resp.Diagnostics {
		switch d.Severity {
		case tfprotov6.DiagnosticSeverityError:
			p.t.Fatalf("plan: %s: %s", d.Summary, d.Detail)
		case tfprotov6.DiagnosticSeverityWarning:
			warnings = append(warnings, d.Summary)
		default:
			p.t.Fatalf("plan: a diagnostic of severity %v: %s", d.Severity, d.Summary)
		}
	}

	return warnings
}

const reverseProxy = certificate.ReverseProxySubscriber

// A binding moves the reverse proxy rule for the host the provider connects to
// like any other: its plans warn about nothing, on create, also with a
// certificate_id known only after the apply, on a change of certificate_id, and
// on a destroy that moves the rule back.
func TestCertificateServiceBindingOfTheEndpointsRule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	u, err := url.Parse(f.URL())
	if err != nil {
		t.Fatal(err)
	}

	host := u.Hostname()
	rule := f.SetReverseProxyRule(map[string]any{"description": "tfacc-endpoint", "frontend": map[string]any{"fqdn": host, "port": 443, "protocol": 1}})

	c, _ := dsmtest.FakeClient(t, f)
	tc := acctest.NewTestCertificate(t, "tfacc-a.example.com")

	other, err := certificate.Import(context.Background(), c, "", "tfacc-other", false, certificate.Material{Key: tc.Key, Certificate: tc.Cert})
	if err != nil {
		t.Fatal(err)
	}

	p := newEndpointPlanner(t, f)

	silent := func(what string, warnings []string) {
		t.Helper()

		if len(warnings) > 0 {
			t.Errorf("%s: warned %q", what, warnings)
		}
	}

	silent("create with a certificate known after the apply", p.plan(p.null(), p.binding(rule, nil, false, ""), p.binding(rule, nil, false, "")))
	silent("create with another certificate", p.plan(p.null(), p.binding(rule, other.ID, false, ""), p.binding(rule, other.ID, false, "")))

	prior := p.binding(rule, dsmfake.DefaultCertificateID, true, host)
	silent("certificate_id change", p.plan(prior, p.binding(rule, other.ID, true, host), p.binding(rule, other.ID, false, "")))
	silent("certificate_id change to one known after the apply", p.plan(prior, p.binding(rule, nil, true, host), p.binding(rule, nil, false, "")))

	// The rule moves to the other certificate, as the binding's apply does.
	f.BindCertificate(reverseProxy, rule, other.ID)

	silent("destroy that moves the rule back", p.plan(p.binding(rule, other.ID, true, host), p.null(), p.null()))
}

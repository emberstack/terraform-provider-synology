package security_test

import (
	"context"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// With the write guard on, every settings resource of the family needs
// settings writes allowed, and nothing reaches DSM otherwise.
func TestSecuritySettingsWriteGuard(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ typ, body, apiMethod string }{
		"autoblock": {"synology_security_autoblock", "  enabled = true\n  attempts = 50\n", autoBlockAPI + ".set"},
		"dos":       {"synology_security_dos_protection", "  adapters = { pppoe = true }\n", dosAPI + ".set"},
		"advisor":   {"synology_security_advisor", "  schedule_hour = 1\n", scanAPI + ".set"},
		"alert":     {"synology_security_advisor_alert", bruteForce + "  thresholds = { thresh_fails = 3 }\n", alertAPI + ".set"},
		"account":   {"synology_security_account_protection", "  untrusted_attempts = 9\n", smartBlockAPI + ".set"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, acctest.Prefix)),
				Steps: []resource.TestStep{{
					Config:      config(f, tc.typ, tc.body),
					ExpectError: regexp.MustCompile(`settings\s+writes\s+are\s+not\s+allowed`),
				}},
			})

			if n := f.Calls(tc.apiMethod); n != 0 {
				t.Errorf("%d calls to %s reached DSM", n, tc.apiMethod)
			}
		})
	}
}

// A setting the configuration leaves unset may change in DSM between the plan
// and the apply: the apply takes what DSM shows then.
func TestSecuritySettingsChangedAfterPlan(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		typ, before, after string
		api, key           string
		value              any
		attribute, want    string
	}{
		"autoblock": {
			"synology_security_autoblock", "  enabled = true\n  attempts = 50\n", "  enabled = true\n  attempts = 51\n",
			autoBlockAPI, "within_mins", 7, "within_minutes", "7",
		},
		"account": {
			"synology_security_account_protection", "  untrusted_attempts = 50\n", "  untrusted_attempts = 51\n",
			smartBlockAPI, "trust_try", 12, "trusted_attempts", "12",
		},
		"advisor": {
			"synology_security_advisor", "  schedule_hour = 3\n", "  schedule_hour = 4\n",
			advisorAPI, "enable_daily_report", true, "daily_report", "true",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: config(f, tc.typ, tc.before)},
					{
						Config: config(f, tc.typ, tc.after),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.SetSecuritySetting(tc.api, tc.key, tc.value) })},
						},
						Check: resource.TestCheckResourceAttr(tc.typ+".test", tc.attribute, tc.want),
					},
				},
			})
		})
	}
}

// A value inside a map or a set may be unknown until the apply.
func TestSecurityUnknownElements(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		typ, body string
		check     resource.TestCheckFunc
	}{
		"alert": {
			"synology_security_advisor_alert", bruteForce + "  thresholds = { thresh_fails = terraform_data.n.output }\n",
			resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "thresholds.thresh_fails", "3"),
		},
		"advisor": {
			"synology_security_advisor", "  schedule_weekdays = [terraform_data.n.output]\n",
			resource.TestCheckTypeSetElemAttr("synology_security_advisor.test", "schedule_weekdays.*", "3"),
		},
		"dos": {
			"synology_security_dos_protection", "  adapters = { pppoe = terraform_data.n.output == 3 }\n",
			resource.TestCheckResourceAttr("synology_security_dos_protection.test", "adapters.pppoe", "true"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: config(f, tc.typ, tc.body) + "\nresource \"terraform_data\" \"n\" {\n  input = 3\n}\n",
					Check:  tc.check,
				}},
			})
		})
	}
}

// State the released provider (schema version 0) wrote for a setting group
// keeps its attributes and types, and plans nothing to do.
func TestSecuritySettingsReleasedState(t *testing.T) {
	t.Parallel()

	number, boolean, text := tftypes.Number, tftypes.Bool, tftypes.String
	weekdays := tftypes.Set{ElementType: number}

	for name, tc := range map[string]struct {
		typ      string
		released map[string]tftypes.Type
		state    string
		// configured names the attributes the configuration sets, to what
		// state holds.
		configured []string
	}{
		"autoblock": {
			typ: "synology_security_autoblock",
			released: map[string]tftypes.Type{
				"id": text, "enabled": boolean, "attempts": number, "within_minutes": number, "expire_days": number,
			},
			state:      `{"id": "autoblock", "enabled": true, "attempts": 50, "within_minutes": 5, "expire_days": 3}`,
			configured: []string{"enabled", "attempts"},
		},
		"account": {
			typ: "synology_security_account_protection",
			released: map[string]tftypes.Type{
				"id": text, "enabled": boolean, "untrusted_attempts": number, "untrusted_within_minutes": number,
				"untrusted_lock_minutes": number, "trusted_attempts": number, "trusted_within_minutes": number, "trusted_lock_minutes": number,
			},
			state: `{"id": "account_protection", "enabled": true, "untrusted_attempts": 5, "untrusted_within_minutes": 1,
				"untrusted_lock_minutes": 30, "trusted_attempts": 10, "trusted_within_minutes": 1, "trusted_lock_minutes": 30}`,
			configured: []string{"enabled", "trusted_attempts"},
		},
		"advisor": {
			typ: "synology_security_advisor",
			released: map[string]tftypes.Type{
				"id": text, "baseline": text, "schedule_enabled": boolean, "schedule_weekdays": weekdays, "schedule_hour": number,
				"schedule_minute": number, "daily_report": boolean, "monthly_report": boolean, "report_location": text,
			},
			state: `{"id": "security_advisor", "baseline": "custom", "schedule_enabled": true, "schedule_weekdays": [6],
				"schedule_hour": 5, "schedule_minute": 48, "daily_report": false, "monthly_report": false, "report_location": ""}`,
			configured: []string{"schedule_hour"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			srv := configuredServer(t, dsmfake.New(t))
			released := tftypes.Object{AttributeTypes: tc.released}

			upgraded, err := srv.UpgradeResourceState(ctx, &tfprotov6.UpgradeResourceStateRequest{
				TypeName: tc.typ, Version: 0, RawState: &tfprotov6.RawState{JSON: []byte(tc.state)},
			})
			if err != nil {
				t.Fatal(err)
			}

			failOnErrors(t, "upgrade", upgraded.Diagnostics)

			prior, err := upgraded.UpgradedState.Unmarshal(released)
			if err != nil {
				t.Fatalf("the released state's attributes or types changed: %v", err)
			}

			var values map[string]tftypes.Value
			if err := prior.As(&values); err != nil {
				t.Fatal(err)
			}

			for attribute, v := range values {
				if v.IsNull() {
					t.Errorf("%s was lost from the released state", attribute)
				}
			}

			set := map[string]tftypes.Value{}
			for _, attribute := range tc.configured {
				set[attribute] = values[attribute]
			}

			plan, err := srv.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
				TypeName: tc.typ, PriorState: upgraded.UpgradedState, ProposedNewState: upgraded.UpgradedState,
				Config: dynamicObject(t, released, set),
			})
			if err != nil {
				t.Fatal(err)
			}

			failOnErrors(t, "plan", plan.Diagnostics)

			planned, err := plan.PlannedState.Unmarshal(released)
			if err != nil {
				t.Fatal(err)
			}

			if !planned.Equal(prior) {
				t.Errorf("planned %v from the released state %v; want nothing to do", planned, prior)
			}
		})
	}
}

// configuredServer is the provider's protocol server, configured for f.
func configuredServer(t *testing.T, f *dsmfake.Fake) tfprotov6.ProviderServer {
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

	resp, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{
		TerraformVersion: "1.17.1",
		Config: dynamicObject(t, schemas.Provider.ValueType().(tftypes.Object), map[string]tftypes.Value{
			"endpoint":             tftypes.NewValue(tftypes.String, f.URL()),
			"insecure_skip_verify": tftypes.NewValue(tftypes.Bool, true),
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	failOnErrors(t, "configure", resp.Diagnostics)

	return srv
}

// dynamicObject is an object of typ with values, null where values has none.
func dynamicObject(t *testing.T, typ tftypes.Object, values map[string]tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()

	all := map[string]tftypes.Value{}

	for name, attribute := range typ.AttributeTypes {
		all[name] = tftypes.NewValue(attribute, nil)
		if v, ok := values[name]; ok {
			all[name] = v
		}
	}

	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, all))
	if err != nil {
		t.Fatal(err)
	}

	return &dv
}

func failOnErrors(t *testing.T, step string, diags []*tfprotov6.Diagnostic) {
	t.Helper()

	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", step, d.Summary, d.Detail)
		}
	}
}

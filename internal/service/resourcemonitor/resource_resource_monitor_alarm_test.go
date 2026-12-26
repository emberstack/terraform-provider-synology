package resourcemonitor_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/service/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const ruleAPI = "SYNO.ResourceMonitor.EventRule"

func alarmConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "resource \"synology_resource_monitor_alarm\" \"test\" {\n"+body+"}\n")
}

func rulesAre(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.AlarmRules(); len(got) != want {
			return fmt.Errorf("DSM has rules %v, want %d", got, want)
		}

		return nil
	}
}

func TestResourceMonitorAlarm(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	other := f.AddAlarmRule(4, 90, 1, true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             rulesAre(f, 1),
		Steps: []resource.TestStep{
			{
				Config: alarmConfig(f, "  metric    = \"cpu\"\n  threshold = 95\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "id", "0_general_0_0"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "severity", "warning"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "enabled", "true"),
					rulesAre(f, 2),
				),
			},
			{
				// The threshold and the flag change in place.
				Config: alarmConfig(f, "  metric    = \"cpu\"\n  threshold = 90\n  enabled   = false\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_resource_monitor_alarm.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "id", "0_general_0_0"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "threshold", "90"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "enabled", "false"),
				),
			},
			{
				// The metric and severity make up DSM's id: changing them
				// replaces the rule.
				Config: alarmConfig(f, "  metric    = \"load_5\"\n  threshold = 400\n  severity  = \"critical\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_resource_monitor_alarm.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "id", "0_general_2_1"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "metric", "load_5"),
					rulesAre(f, 2),
				),
			},
			{
				ResourceName:      "synology_resource_monitor_alarm.test",
				ImportState:       true,
				ImportStateId:     "0_general_2_1",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_resource_monitor_alarm.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  "synology_resource_monitor_alarm.test",
				ImportState:   true,
				ImportStateId: "cpu rule",
				ExpectError:   regexp.MustCompile(`Import an alarm rule by DSM's id`),
			},
			{
				// A rule deleted in DSM is created again.
				PreConfig: func() { f.RemoveAlarmRule("0_general_2_1") },
				Config:    alarmConfig(f, "  metric    = \"load_5\"\n  threshold = 400\n  severity  = \"critical\"\n"),
				Check:     rulesAre(f, 2),
			},
		},
	})

	if ids := f.AlarmRules(); len(ids) != 1 || ids[0] != other {
		t.Errorf("after destroy DSM has rules %v, want only the one made in DSM, %s", ids, other)
	}
}

// A rule for the same metric and severity, whatever its threshold, is never
// adopted.
func TestResourceMonitorAlarmExists(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	id := f.AddAlarmRule(0, 80, 0, false)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      alarmConfig(f, "  metric    = \"cpu\"\n  threshold = 95\n"),
			ExpectError: regexp.MustCompile(`DSM already has alarm rule "` + id + `"`),
		}},
	})

	if n := f.Calls(ruleAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; an existing rule must not be written", n)
	}
}

func TestResourceMonitorAlarmCreateFailures(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		inject func(f *dsmfake.Fake)
		want   string
		rules  int
	}{
		// DSM refuses: nothing saved.
		"refused": {func(f *dsmfake.Fake) { f.FailOnce(ruleAPI+".set", 120) }, `Creating DSM Resource Monitor alarm`, 0},
		// Another equal rule appeared after the list.
		"exists": {func(f *dsmfake.Fake) { f.FailOnce(ruleAPI+".set", 6106) }, `another rule for the same metric and severity`, 0},
		// The reply was lost, but the rule exists: saved as tainted.
		"lost": {func(f *dsmfake.Fake) { f.FailAfterOnce(ruleAPI+".set", 100) }, `created, but the reply was lost`, 1},
		// Acknowledged but never made.
		"ignored": {func(f *dsmfake.Fake) { f.IgnoreOnce(ruleAPI + ".set") }, `DSM accepted the change, but did not show it`, 0},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			tc.inject(f)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      alarmConfig(f, "  metric    = \"memory\"\n  threshold = 90\n"),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			if n := f.Calls(ruleAPI + ".set"); n != 1 {
				t.Errorf("%d set calls; a create is never sent twice", n)
			}

			// The tainted rule of "lost" is destroyed when the test ends.
			if got := len(f.AlarmRules()); got > tc.rules {
				t.Errorf("DSM has %d rules, want at most %d", got, tc.rules)
			}
		})
	}
}

func TestResourceMonitorAlarmValidation(t *testing.T) {
	t.Parallel()

	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	number := func(v int) tftypes.Value { return tftypes.NewValue(tftypes.Number, v) }

	cases := map[string]struct {
		values map[string]tftypes.Value
		want   string
	}{
		"valid":     {map[string]tftypes.Value{"metric": str("cpu"), "threshold": number(60)}, ""},
		"threshold": {map[string]tftypes.Value{"metric": str("cpu"), "threshold": number(-1)}, "threshold must not be negative."},
		"metric":    {map[string]tftypes.Value{"metric": str("disk"), "threshold": number(50)}, "metric must be one of"},
		"severity":  {map[string]tftypes.Value{"metric": str("memory"), "threshold": number(50), "severity": str("info")}, "severity must be"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r, ok := resourcemonitor.NewResourceMonitorAlarmResource().(fwresource.ResourceWithValidateConfig)
			if !ok {
				t.Fatal("the resource does not validate its configuration")
			}

			ctx := context.Background()

			var s fwresource.SchemaResponse

			r.Schema(ctx, fwresource.SchemaRequest{}, &s)

			typ, ok := s.Schema.Type().TerraformType(ctx).(tftypes.Object)
			if !ok {
				t.Fatal("the schema's type is not an object")
			}

			attrs := map[string]tftypes.Value{}

			for name, at := range typ.AttributeTypes {
				attrs[name] = tftypes.NewValue(at, nil)
				if v, ok := tc.values[name]; ok {
					attrs[name] = v
				}
			}

			var resp fwresource.ValidateConfigResponse

			config := tfsdk.Config{Schema: s.Schema, Raw: tftypes.NewValue(typ, attrs)}
			r.ValidateConfig(ctx, fwresource.ValidateConfigRequest{Config: config}, &resp)

			errs := resp.Diagnostics.Errors()

			switch {
			case tc.want == "" && len(errs) > 0:
				t.Errorf("unexpected errors: %v", errs)
			case tc.want != "" && (len(errs) != 1 || !strings.Contains(errs[0].Detail(), tc.want)):
				t.Errorf("errors %v, want one that says %q", errs, tc.want)
			}
		})
	}
}

// A rule on a resource the provider does not know is not imported.
func TestResourceMonitorAlarmNotManaged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	id := f.AddAlarmRule(9, 90, 0, true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:        alarmConfig(f, "  metric    = \"cpu\"\n  threshold = 90\n"),
			ResourceName:  "synology_resource_monitor_alarm.test",
			ImportState:   true,
			ImportStateId: id,
			ExpectError:   regexp.MustCompile(`is\s+not\s+a\s+rule\s+on\s+a\s+system\s+resource`),
		}},
	})
}

// A rule deleted in DSM between the plan and its apply is not written.
func TestResourceMonitorAlarmGoneAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: alarmConfig(f, "  metric    = \"cpu\"\n  threshold = 95\n")},
			{
				Config: alarmConfig(f, "  metric    = \"cpu\"\n  threshold = 90\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.RemoveAlarmRule("0_general_0_0") })},
				},
				ExpectError: regexp.MustCompile(`"0_general_0_0"\s+was\s+deleted\s+outside\s+Terraform`),
			},
		},
	})

	if n := f.Calls(ruleAPI + ".set"); n != 1 {
		t.Errorf("%d set calls, want the create only", n)
	}
}

// Alarm rule writes never overlap: DSM keeps the rules as one list, and the
// provider holds one lock from the list before each create, update or delete
// to the list that confirms it. The fake holds each write a while and fails
// the test on any rule call that arrives meanwhile.
func TestResourceMonitorAlarmWritesSerialised(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.CheckSerialAlarmRuleWrites()

	config := func(threshold int) string {
		var b strings.Builder

		for i, m := range []string{"cpu", "load_1", "load_5", "load_15", "memory"} {
			fmt.Fprintf(&b, "resource \"synology_resource_monitor_alarm\" \"a%d\" {\n  metric    = %q\n  threshold = %d\n}\n\n", i, m, threshold+i)
		}

		return acctest.FakeConfig(f, b.String())
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             rulesAre(f, 0),
		Steps: []resource.TestStep{
			{Config: config(80), Check: rulesAre(f, 5)},
			{Config: config(85), Check: resource.TestCheckResourceAttr("synology_resource_monitor_alarm.a4", "threshold", "89")},
		},
	})
}

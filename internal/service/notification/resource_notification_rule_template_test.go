package notification_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/service/notification"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func templateConfig(f *dsmfake.Fake, name string, events ...string) string {
	return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_notification_rule_template\" \"test\" {\n  name           = %q\n  enabled_events = [%s]\n}\n",
		name, `"`+strings.Join(events, `", "`)+`"`))
}

func TestNotificationRuleTemplate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "id", "4"),
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "2"),
				),
			},
			{
				Config: templateConfig(f, "storage", "DiskFull"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_notification_rule_template.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "name", "storage"),
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "1"),
				),
			},
			{ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateId: "4", ImportStateVerify: true},
			{ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				ResourceName: "synology_notification_rule_template.test", ImportState: true, ImportStateId: "all",
				ExpectError: regexp.MustCompile(`Import a rule template by its id`),
			},
			{
				Config:      templateConfig(f, "storage", "DiskFull", "NoSuchEvent"),
				ExpectError: regexp.MustCompile(`DSM knows no event NoSuchEvent`),
			},
			{
				PreConfig: func() { f.RemoveTemplate("storage") },
				Config:    templateConfig(f, "storage", "DiskFull"),
				Check:     resource.TestCheckResourceAttr("synology_notification_rule_template.test", "id", "5"),
			},
		},
	})
}

func TestNotificationRuleTemplateRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "Critical", "DiskFull"), ExpectError: regexp.MustCompile(`DSM already has a rule template named "Critical"`)},
		},
	})

	if n := f.Calls(templateAPI + ".create"); n != 0 {
		t.Errorf("%d create calls; a refused template writes nothing", n)
	}
}

func TestNotificationRuleTemplateValidation(t *testing.T) {
	t.Parallel()

	events := func(tags ...tftypes.Value) tftypes.Value {
		return tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, append([]tftypes.Value{}, tags...))
	}

	cases := map[string]struct {
		values map[string]tftypes.Value
		want   string
	}{
		"valid":      {map[string]tftypes.Value{"name": str("x"), "enabled_events": events(str("DiskFull"))}, ""},
		"no events":  {map[string]tftypes.Value{"name": str("x"), "enabled_events": events()}, ""},
		"empty name": {map[string]tftypes.Value{"name": str(""), "enabled_events": events(str("DiskFull"))}, "name must not be empty"},
		"blank name": {map[string]tftypes.Value{"name": str(" "), "enabled_events": events(str("DiskFull"))}, "name must not be empty"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			checkConfig(t, notification.NewNotificationRuleTemplateResource(), tc.values, tc.want)
		})
	}
}

// A rename to another template's name is refused before anything is sent.
func TestNotificationRuleTemplateNameTaken(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(second string) string {
		return templateConfig(f, "disks", "DiskFull") + fmt.Sprintf(`
resource "synology_notification_rule_template" "second" {
  name           = %q
  enabled_events = ["SystemBoot"]
}
`, second)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("boots")},
			{Config: config("disks"), ExpectError: regexp.MustCompile(`another\s+rule\s+template\s+named\s+"disks"`)},
		},
	})

	if n := f.Calls(templateAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a refused rename writes nothing", n)
	}
}

// A template deleted in DSM between the plan and its apply is not written.
func TestNotificationRuleTemplateGoneAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "disks", "DiskFull")},
			{
				Config: templateConfig(f, "disks", "SystemBoot"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.RemoveTemplate("disks") })},
				},
				ExpectError: regexp.MustCompile(`Rule\s+template\s+4\s+was\s+deleted\s+outside\s+Terraform`),
			},
		},
	})

	if n := f.Calls(templateAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a template that is gone must not be written", n)
	}
}

// A template renamed in DSM under its id is refused the same way.
func TestNotificationRuleTemplateReplacedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	refused := regexp.MustCompile(`(?s)rule\s+template\s+with\s+id\s+4\s+is\s+named\s+"theirs".*will\s+not\s+change\s+or\s+delete\s+it`)
	renamed := []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.RenameTemplate("disks", "theirs") })}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "disks", "DiskFull")},
			{
				PreConfig:   func() { f.RenameTemplate("disks", "theirs") },
				Config:      templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				ExpectError: refused,
			},
			{
				PreConfig: func() { f.RenameTemplate("theirs", "disks") },
				Config:    templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				Check:     resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "2"),
			},
			{
				// Renamed between the plan and its apply: an update,
				Config:           templateConfig(f, "disks", "SystemBoot"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: renamed},
				ExpectError:      refused,
			},
			{
				// and a destroy.
				PreConfig:        func() { f.RenameTemplate("theirs", "disks") },
				Config:           templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				Destroy:          true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: renamed},
				ExpectError:      refused,
			},
			{
				PreConfig: func() { f.RenameTemplate("theirs", "disks") },
				Config:    templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
			},
		},
	})

	if n := f.Calls(templateAPI + ".set"); n != 1 {
		t.Errorf("%d set calls, want the one after the name came back first", n)
	}
}

// An event the template holds that DSM's event list does not name is not
// managed: it never shows in state, so the plan stays empty, and an update
// leaves it as it was, since a set keeps the events it does not name.
func TestNotificationRuleTemplateUnlistedEvents(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	kept := func(want bool) resource.TestCheckFunc {
		return check(func() bool {
			on, held := f.TemplateEvent("disks", "RemovedPackageEvent")
			return held && on == want
		}, "the update changed the unlisted event; want it held and on=%v", want)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "disks", "DiskFull")},
			{
				PreConfig: func() { f.SetTemplateEvent("disks", "RemovedPackageEvent", true) },
				Config:    templateConfig(f, "disks", "DiskFull"),
				PlanOnly:  true,
			},
			{
				Config: templateConfig(f, "disks", "DiskFull", "SystemBoot"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "2"),
					kept(true),
				),
			},
			{
				PreConfig: func() { f.SetTemplateEvent("disks", "RemovedPackageEvent", false) },
				Config:    templateConfig(f, "disks", "SystemBoot"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_notification_rule_template.test", "enabled_events.#", "1"),
					kept(false),
				),
			},
		},
	})
}

// The events are authoritative: an apply that finds them changed in DSM
// since the plan stops instead of overwriting the change.
func TestNotificationRuleTemplateEventsChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: templateConfig(f, "disks", "DiskFull")},
			{
				Config: templateConfig(f, "disks", "DiskFull", "VolumeCrashed"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.SetTemplateEvent("disks", "SystemBoot", true) })},
				},
				ExpectError: regexp.MustCompile(`Rule template events changed after the plan`),
			},
		},
	})

	if n := f.Calls(templateAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; the stale apply must write nothing", n)
	}
}

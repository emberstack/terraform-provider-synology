package security_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	scanAPI    = "SYNO.Core.SecurityScan.Conf"
	advisorAPI = "SYNO.SecurityAdvisor.Conf"
)

func TestSecurityAdvisorLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dsmHas(f, scanAPI, "hour", 3),
		Steps: []resource.TestStep{
			{
				// The schedule is written whole, with DSM's task id.
				Config: config(f, "synology_security_advisor", "  schedule_hour = 3\n  schedule_minute = 15\n  monthly_report = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_advisor.test", "id", "security_advisor"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "baseline", "custom"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_enabled", "true"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_weekdays.#", "1"),
					resource.TestCheckTypeSetElemAttr("synology_security_advisor.test", "schedule_weekdays.*", "6"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_hour", "3"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "monthly_report", "true"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "daily_report", "false"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "report_location", ""),
					dsmHas(f, scanAPI, "minute", 15),
					dsmHas(f, scanAPI, "weekday", "6"),
					dsmHas(f, advisorAPI, "enable_monthly_report", true),
					sent(f, advisorAPI+".set", "[enable_monthly_report]"),
				),
			},
			{
				Config: config(f, "synology_security_advisor",
					"  schedule_hour = 3\n  schedule_minute = 15\n  schedule_weekdays = [3, 1]\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmHas(f, scanAPI, "weekday", "1,3"),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "schedule_weekdays.#", "2"),
					sent(f, scanAPI+".set", "[Input]"),
					calls(f, advisorAPI+".set", 1),
				),
			},
			{
				PreConfig: func() { f.SetSecuritySetting(advisorAPI, "enable_daily_report", true) },
				Config: config(f, "synology_security_advisor",
					"  schedule_hour = 3\n  schedule_minute = 15\n  schedule_weekdays = [3, 1]\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				ResourceName:      "synology_security_advisor.test",
				ImportState:       true,
				ImportStateId:     "security_advisor",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_security_advisor.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: config(f, "synology_security_advisor",
					"  schedule_enabled = false\n  schedule_hour = 3\n  schedule_minute = 15\n  schedule_weekdays = [3, 1]\n  monthly_report = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmHas(f, scanAPI, "enableSchedule", false),
					dsmHas(f, advisorAPI, "enable_monthly_report", false),
					resource.TestCheckResourceAttr("synology_security_advisor.test", "daily_report", "true"),
				),
			},
		},
	})
}

func TestSecurityAdvisorRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, "synology_security_advisor", "  baseline = \"office\"\n"), ExpectError: regexp.MustCompile(`DSM\s+has\s+the\s+baselines\s+"home",\s+"company",\s+"custom"`)},
			{Config: config(f, "synology_security_advisor", "  schedule_hour = 24\n"), ExpectError: regexp.MustCompile(`schedule_hour\s+must\s+be\s+between\s+0\s+and\s+23`)},
			{Config: config(f, "synology_security_advisor", "  schedule_weekdays = [7]\n"), ExpectError: regexp.MustCompile(`Days\s+are\s+0`)},
			{Config: config(f, "synology_security_advisor", "  schedule_weekdays = [null]\n"), ExpectError: regexp.MustCompile(`Days\s+are\s+0`)},
			{Config: config(f, "synology_security_advisor", "  report_location = \"/docs\"\n"), ExpectError: regexp.MustCompile(`without\s+a\s+leading\s+slash`)},
			{Config: config(f, "synology_security_advisor", "  schedule_weekdays = []\n"), Check: dsmHas(f, scanAPI, "weekday", "")},
		},
	})
}

// The baseline in force is not written: any write of it resets the custom
// checklist's real-time checks. A change goes to both APIs, and goes again
// when the second write failed.
func TestSecurityAdvisorBaseline(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, "synology_security_advisor", "  baseline = \"custom\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_advisor.test", "baseline", "custom"),
					calls(f, scanAPI+".set", 0),
					calls(f, advisorAPI+".set", 0),
				),
			},
			{
				PreConfig:   func() { f.FailOnce(scanAPI+".set", 120) },
				Config:      config(f, "synology_security_advisor", "  baseline = \"company\"\n"),
				ExpectError: regexp.MustCompile(`Writing\s+DSM\s+Security\s+Advisor\s+settings`),
			},
			{
				Config: config(f, "synology_security_advisor", "  baseline = \"company\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_advisor.test", "baseline", "company"),
					dsmHas(f, scanAPI, "defaultGroup", "company"),
					dsmHas(f, scanAPI, "hour", 5),
					sent(f, advisorAPI+".set", "[group]"),
					calls(f, advisorAPI+".set", 2),
					calls(f, scanAPI+".set", 2),
				),
			},
		},
	})
}

// Without the task DSM keeps the schedule in, the schedule is not written.
func TestSecurityAdvisorWithoutTask(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetSecuritySetting(scanAPI, "scheduleTaskId", nil)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, "synology_security_advisor", "  schedule_hour = 1\n"),
			ExpectError: regexp.MustCompile(`did\s+not\s+report\s+the\s+Task\s+Scheduler\s+task`),
		}},
	})

	if n := f.Calls(scanAPI + ".set"); n != 0 {
		t.Errorf("%d set calls without a task id", n)
	}
}

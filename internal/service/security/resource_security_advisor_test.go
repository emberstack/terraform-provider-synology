package security_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	scanAPI    = "SYNO.Core.SecurityScan.Conf"
	advisorAPI = "SYNO.SecurityAdvisor.Conf"
	alertAPI   = "SYNO.SecurityAdvisor.Conf.Checklist.Alert"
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
		},
	})
}

func TestSecurityAdvisorRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, "synology_security_advisor", "  baseline = \"office\"\n"), ExpectError: regexp.MustCompile(`Invalid\s+Configuration\s+for\s+Read-Only\s+Attribute`)},
			{Config: config(f, "synology_security_advisor", "  schedule_hour = 24\n"), ExpectError: regexp.MustCompile(`schedule_hour\s+must\s+be\s+0\s+to\s+23`)},
			{Config: config(f, "synology_security_advisor", "  schedule_weekdays = [7]\n"), ExpectError: regexp.MustCompile(`Days\s+are\s+0`)},
			{Config: config(f, "synology_security_advisor", "  schedule_weekdays = []\n"), ExpectError: regexp.MustCompile(`at\s+least\s+one\s+day`)},
			{Config: config(f, "synology_security_advisor", "  report_location = \"/docs\"\n"), ExpectError: regexp.MustCompile(`without\s+a\s+leading\s+slash`)},
		},
	})
}

func threshold(f *dsmfake.Fake, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.AlertThreshold("brute_force_attack", "BruteForceAttack", key); fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

const bruteForce = `  analyzer = "brute_force_attack"
  label    = "BruteForceAttack"
`

func TestSecurityAdvisorAlertLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             threshold(f, "thresh_fails", 20),
		Steps: []resource.TestStep{
			{
				// Every threshold is sent, as the Control Panel does.
				Config: config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_fails = 20 }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "id", "brute_force_attack/BruteForceAttack"),
					resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "thresholds.%", "1"),
					resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "thresholds.thresh_fails", "20"),
					threshold(f, "thresh_fails", 20),
					threshold(f, "thresh_minutes", 5),
					sent(f, alertAPI+".set", "[analyzer config label]"),
				),
			},
			{
				PreConfig:        func() { f.SetAlertThreshold("brute_force_attack", "BruteForceAttack", "thresh_minutes", 9) },
				Config:           config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_fails = 20 }\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_fails = 20, thresh_minutes = 10 }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					threshold(f, "thresh_minutes", 10),
					calls(f, alertAPI+".set", 2),
				),
			},
			{
				ResourceName:      "synology_security_advisor_alert.test",
				ImportState:       true,
				ImportStateId:     "brute_force_attack/BruteForceAttack",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_security_advisor_alert.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  "synology_security_advisor_alert.test",
				ImportState:   true,
				ImportStateId: "brute_force_attack",
				ExpectError:   regexp.MustCompile(`with\s+the\s+ID\s+.<analyzer>/<label>`),
			},
		},
	})
}

func TestSecurityAdvisorAlertRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_fails = 0 }\n"),
				ExpectError: regexp.MustCompile(`at\s+least\s+1`),
			},
			{
				Config:      config(f, "synology_security_advisor_alert", "  analyzer = \"abnormal_login\"\n  label = \"AbnormalLogin\"\n"),
				ExpectError: regexp.MustCompile(`no\s+real-time\s+check\s+abnormal_login/AbnormalLogin\s+with\s+thresholds;\s+the\s+checks\s+with\s+thresholds\s+are\s+"brute_force_attack/BruteForceAttack"`),
			},
			{
				// The last step: the destroy runs with its configuration.
				Config:      config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_hours = 2 }\n"),
				ExpectError: regexp.MustCompile(`has\s+the\s+thresholds\s+"thresh_fails",\s+"thresh_minutes"`),
			},
		},
	})

	if n := f.Calls(alertAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; refusals write nothing", n)
	}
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

// With the write guard on, every settings resource of the family needs
// settings writes allowed, and nothing reaches DSM otherwise.
func TestSecuritySettingsWriteGuard(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ typ, body, apiMethod string }{
		"dos":     {"synology_security_dos_protection", "  adapters = { pppoe = true }\n", dosAPI + ".set"},
		"advisor": {"synology_security_advisor", "  schedule_hour = 1\n", scanAPI + ".set"},
		"alert":   {"synology_security_advisor_alert", bruteForce + "  thresholds = { thresh_fails = 3 }\n", alertAPI + ".set"},
		"account": {"synology_security_account_protection", "  untrusted_attempts = 9\n", smartBlockAPI + ".set"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, "SYNOLOGY_ACC_WRITE_PREFIX", acctest.Prefix)),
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

// An empty map manages no threshold: state shows none, also after a refresh,
// and nothing is written.
func TestSecurityAdvisorAlertEmptyMap(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	empty := config(f, "synology_security_advisor_alert", "  analyzer   = \"brute_force_attack\"\n  label      = \"BruteForceAttack\"\n  thresholds = {}\n")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: empty,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_security_advisor_alert.test", "thresholds.%", "0"),
					calls(f, "SYNO.SecurityAdvisor.Conf.Checklist.Alert.set", 0)),
			},
			{Config: empty, PlanOnly: true},
		},
	})
}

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

const alertAPI = "SYNO.SecurityAdvisor.Conf.Checklist.Alert"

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
				Config:      config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_fails = -1 }\n"),
				ExpectError: regexp.MustCompile(`must\s+not\s+be\s+negative`),
			},
			{
				Config:      config(f, "synology_security_advisor_alert", "  analyzer = \"abnormal_login\"\n  label = \"AbnormalLogin\"\n"),
				ExpectError: regexp.MustCompile(`no\s+real-time\s+check\s+abnormal_login/AbnormalLogin\s+with\s+thresholds;\s+the\s+checks\s+with\s+thresholds\s+are\s+"brute_force_attack/BruteForceAttack"`),
			},
			{
				Config:      config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_fails = null }\n"),
				ExpectError: regexp.MustCompile(`"thresh_fails"\s+is\s+null`),
			},
			{
				Config:      config(f, "synology_security_advisor_alert", "  analyzer = \"brute/force\"\n  label = \"BruteForceAttack\"\n"),
				ExpectError: regexp.MustCompile(`analyzer\s+must\s+be\s+DSM's\s+name`),
			},
			{
				Config:      config(f, "synology_security_advisor_alert", bruteForce+"  thresholds = { thresh_hours = 2 }\n"),
				ExpectError: regexp.MustCompile(`has\s+the\s+thresholds\s+"thresh_fails",\s+"thresh_minutes"`),
			},
		},
	})

	if n := f.Calls(alertAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; refusals write nothing", n)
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
					calls(f, alertAPI+".set", 0)),
			},
			{Config: empty, PlanOnly: true},
		},
	})
}

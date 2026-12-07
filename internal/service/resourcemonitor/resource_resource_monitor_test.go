package resourcemonitor_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const settingAPI = "SYNO.ResourceMonitor.Setting"

func settingHolds(f *dsmfake.Fake, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(settingAPI)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s = %v, want %v", key, got, want)
		}

		return nil
	}
}

func setCalls(f *dsmfake.Fake, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(settingAPI + ".set"); got != want {
			return fmt.Errorf("%d set calls, want %d", got, want)
		}

		return nil
	}
}

func TestResourceMonitor(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(body string) string {
		return acctest.FakeConfig(f, "resource \"synology_resource_monitor\" \"test\" {\n"+body+"}\n")
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves DSM as it is.
		CheckDestroy: settingHolds(f, "enable_history", true),
		Steps: []resource.TestStep{
			{
				Config: config("  history_enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_resource_monitor.test", "id", "resource_monitor"),
					resource.TestCheckResourceAttr("synology_resource_monitor.test", "history_enabled", "true"),
					settingHolds(f, "enable_history", true),
					setCalls(f, 1),
				),
			},
			{
				// Unset, the setting is not managed: a change in DSM shows and
				// plans nothing.
				PreConfig: func() { f.ChangeSetting(settingAPI, "enable_history", false) },
				Config:    config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_resource_monitor.test", "history_enabled", "false"),
					setCalls(f, 1),
				),
			},
			{
				Config: config("  history_enabled = true\n"),
				Check:  resource.ComposeAggregateTestCheckFunc(settingHolds(f, "enable_history", true), setCalls(f, 2)),
			},
			{
				ResourceName:      "synology_resource_monitor.test",
				ImportState:       true,
				ImportStateId:     "resource_monitor",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_resource_monitor.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:  "synology_resource_monitor.test",
				ImportState:   true,
				ImportStateId: "monitor",
				ExpectError:   regexp.MustCompile(`only\s+import\s+ID\s+is\s+"resource_monitor"`),
			},
		},
	})
}

func TestResourceMonitorWriteFailures(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		inject func(f *dsmfake.Fake)
		want   string
		holds  bool
	}{
		"refused":  {func(f *dsmfake.Fake) { f.FailOnce(settingAPI+".set", 120) }, `Writing DSM Resource Monitor settings`, false},
		"ignored":  {func(f *dsmfake.Fake) { f.IgnoreOnce(settingAPI + ".set") }, `DSM accepted the change, but did not show it`, false},
		"lost":     {func(f *dsmfake.Fake) { f.FailAfterOnce(settingAPI+".set", 100) }, ``, true},
		"settings": {nil, `settings\s+writes\s+are\s+not\s+allowed`, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			factories := acctest.FakeFactories(f)

			if tc.inject != nil {
				tc.inject(f)
			} else {
				factories = acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, acctest.Prefix))
			}

			step := resource.TestStep{Config: acctest.FakeConfig(f, "resource \"synology_resource_monitor\" \"test\" {\n  history_enabled = true\n}\n")}
			if tc.want != "" {
				step.ExpectError = regexp.MustCompile(tc.want)
			}

			resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{step}})

			if got := f.Settings(settingAPI)["enable_history"]; got != tc.holds {
				t.Errorf("DSM enable_history = %v, want %v", got, tc.holds)
			}

			if n, want := f.Calls(settingAPI+".set"), map[bool]int{true: 0, false: 1}[tc.inject == nil]; n != want {
				t.Errorf("%d set calls, want %d; a write is never sent twice", n, want)
			}
		})
	}
}

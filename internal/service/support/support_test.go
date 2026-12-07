package support_test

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

func holds(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(api)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

const (
	serviceAPI = "SYNO.SupportService.Setting"
	formAPI    = "SYNO.Core.SupportForm.Service"
	collectAPI = "SYNO.Core.DataCollect"
)

func config(f *dsmfake.Fake, remote, fast, analytics bool) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_support_access" "test" {
  remote_support_enabled = %t
  fast_support           = %t
  device_analytics       = %t
}
`, remote, fast, analytics))
}

// The all-off baseline on a DSM that has it writes nothing. Turning a switch
// on writes its own API only; the live tests never do.
func TestSupportAccess(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, false, false, false),
				Check: func(*terraform.State) error {
					for _, api := range []string{serviceAPI, formAPI, collectAPI} {
						if n := f.Calls(api + ".set"); n != 0 {
							return fmt.Errorf("%d %s set calls; the baseline DSM already has needs none", n, api)
						}
					}

					return nil
				},
			},
			{
				Config: config(f, true, false, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, formAPI, "enable_support_channel", true),
					holds(f, formAPI, "fan_debug_en", false),
					func(*terraform.State) error {
						if f.Calls(serviceAPI+".set")+f.Calls(collectAPI+".set") != 0 {
							return fmt.Errorf("a switch that did not change was written")
						}

						return nil
					},
				),
			},
			{
				Config: config(f, false, true, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, formAPI, "enable_support_channel", false),
					holds(f, serviceAPI, "fast_support", true),
					holds(f, collectAPI, "enable", true),
				),
			},
			{
				// A switch turned on in DSM shows as drift.
				PreConfig: func() { f.ChangeSetting(formAPI, "enable_support_channel", true) },
				Config:    config(f, false, true, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_support_access.test", plancheck.ResourceActionUpdate)},
				},
				Check: holds(f, formAPI, "enable_support_channel", false),
			},
			{ResourceName: "synology_support_access.test", ImportState: true, ImportStateId: "support_access", ImportStateVerify: true},
			{ResourceName: "synology_support_access.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				ResourceName: "synology_support_access.test", ImportState: true, ImportStateId: "support",
				ExpectError: regexp.MustCompile(`only\s+import\s+ID\s+is\s+"support_access"`),
			},
		},
	})
}

// A refused write of one switch stops before the next.
func TestSupportAccessRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce(formAPI+".set", 120)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, true, true, false),
			ExpectError: regexp.MustCompile(`Writing DSM support access settings`),
		}},
	})

	if f.Calls(serviceAPI+".set") != 0 || f.Settings(formAPI)["enable_support_channel"] != false {
		t.Errorf("after a refused write DSM changed")
	}
}

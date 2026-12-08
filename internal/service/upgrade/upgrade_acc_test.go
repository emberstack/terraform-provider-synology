package upgrade_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	dsmupgrade "github.com/emberstack/terraform-provider-synology/internal/dsm/upgrade"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccDSMUpdate moves DSM's update policy away from the one it has and
// back, with a schedule three days from today (at least two in any time
// zone), and imports it. From notify it moves to important for one step; it
// never chooses latest, so the test DSM is never set to install a newer
// release by itself. From an automatic policy it moves to notify. The
// snapshot puts the policy and the schedule back.
func TestAccDSMUpdate(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (dsmupgrade.Settings, error) {
		s, err := dsmupgrade.GetSettings(ctx, c)
		if err == nil && (s.AutoUpdate == nil || s.Schedule == nil) {
			err = errors.New("DSM reports no update policy or schedule")
		}

		return s, err
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, s dsmupgrade.Settings) error {
		return dsmupgrade.Set(ctx, c, s.AutoUpdate, s.Schedule)
	})

	before, err := read(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// The resource's names for DSM's values.
	name := map[string]string{
		dsmupgrade.AutoUpdateImportant: "important",
		dsmupgrade.AutoUpdateLatest:    "latest",
		dsmupgrade.AutoUpdateNotify:    "notify",
	}

	start, known := name[*before.AutoUpdate]
	if !known {
		t.Skipf("DSM's update policy %q is none the resource offers", *before.AutoUpdate)
	}

	other := "notify"
	if start == "notify" {
		other = "important"
	}

	day := (int(time.Now().UTC().Weekday()) + 3) % 7
	config := func(policy string, minute int) string {
		return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_dsm_update" "test" {
  auto_update     = %q
  schedule_days   = [%d]
  schedule_hour   = 3
  schedule_minute = %d
}
`, policy, day, minute))
	}

	const res = "synology_dsm_update.test"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(other, 0),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "auto_update", other),
					resource.TestCheckResourceAttr(res, "schedule_days.#", "1"),
					resource.TestCheckTypeSetElemAttr(res, "schedule_days.*", fmt.Sprint(day)),
					resource.TestCheckResourceAttr(res, "schedule_hour", "3"),
					resource.TestCheckResourceAttr(res, "schedule_minute", "0"),
				),
			},
			{
				Config: config(start, 30),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "auto_update", start),
					resource.TestCheckResourceAttr(res, "schedule_minute", "30"),
				),
			},
			{ResourceName: res, ImportState: true, ImportStateId: "dsm_update", ImportStateVerify: true},
			{ResourceName: res, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

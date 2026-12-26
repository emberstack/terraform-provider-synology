package resourcemonitor_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	dsmresourcemonitor "github.com/emberstack/terraform-provider-synology/internal/dsm/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccResourceMonitor flips the usage history and puts it back.
func TestAccResourceMonitor(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (bool, error) {
			s, err := dsmresourcemonitor.GetSettings(ctx, c)
			if err != nil || s.HistoryEnabled == nil {
				return false, fmt.Errorf("reading Resource Monitor settings: %w", err)
			}

			return *s.HistoryEnabled, nil
		},
		func(ctx context.Context, history bool) error { return dsmresourcemonitor.SetSettings(ctx, c, history) })

	s, err := dsmresourcemonitor.GetSettings(context.Background(), c)
	if err != nil || s.HistoryEnabled == nil {
		t.Fatalf("reading Resource Monitor settings: %v", err)
	}

	config := func(history bool) string {
		return acctest.LiveConfig(fmt.Sprintf("resource \"synology_resource_monitor\" \"test\" {\n  history_enabled = %t\n}\n", history))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(!*s.HistoryEnabled),
				Check:  resource.TestCheckResourceAttr("synology_resource_monitor.test", "history_enabled", fmt.Sprint(!*s.HistoryEnabled)),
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
				Config: config(*s.HistoryEnabled),
				Check:  resource.TestCheckResourceAttr("synology_resource_monitor.test", "history_enabled", fmt.Sprint(*s.HistoryEnabled)),
			},
		},
	})
}

// TestAccResourceMonitorAlarm creates, changes, imports and deletes a CPU
// alarm rule. Its thresholds are acctest.AlarmMarkers, by which the sweep
// finds a rule a killed run left, before and after the test.
func TestAccResourceMonitorAlarm(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t, acctest.ResourceMonitorAlarms)

	if !slices.Contains(acctest.AlarmMarkers, 96) || !slices.Contains(acctest.AlarmMarkers, 97) {
		t.Fatal("the test's thresholds, 96 and 97, must be alarm markers, or the sweep cannot find a rule it leaves")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		// The rules of both steps, by the names the sweep gives them.
		CheckDestroy: acctest.CheckGone(c, acctest.ResourceMonitorAlarms, acctest.Prefix+"alarm-0_general_0_0", acctest.Prefix+"alarm-0_general_0_1"),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig("resource \"synology_resource_monitor_alarm\" \"test\" {\n  metric    = \"cpu\"\n  threshold = 97\n}\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("synology_resource_monitor_alarm.test", "id"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "severity", "warning"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "enabled", "true"),
				),
			},
			{
				Config: acctest.LiveConfig("resource \"synology_resource_monitor_alarm\" \"test\" {\n  metric    = \"cpu\"\n  threshold = 96\n  severity  = \"critical\"\n  enabled   = false\n}\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "threshold", "96"),
					resource.TestCheckResourceAttr("synology_resource_monitor_alarm.test", "enabled", "false"),
				),
			},
			{
				ResourceName:      "synology_resource_monitor_alarm.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_resource_monitor_alarm.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

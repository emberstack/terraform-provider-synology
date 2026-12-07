// Package resourcemonitor holds synology_resource_monitor and
// synology_resource_monitor_alarm: Resource Monitor's usage history and its
// alarm rules.
package resourcemonitor

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmresourcemonitor "github.com/emberstack/terraform-provider-synology/internal/dsm/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// NewResourceMonitorResource returns the synology_resource_monitor resource.
func NewResourceMonitorResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "resource_monitor",
		Group:       "resource_monitor",
		Kind:        "Resource Monitor settings",
		Description: "Resource Monitor's settings (Resource Monitor > Settings).",
		Settings: []settingsgroup.Setting{
			{Name: "history_enabled", Kind: settingsgroup.Bool, Description: "Whether DSM keeps the history of resource usage, so Resource Monitor can show past days."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			s, err := dsmresourcemonitor.GetSettings(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.BoolValue(v, "history_enabled", s.HistoryEnabled)

			return v, nil
		},
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			return dsmresourcemonitor.SetSettings(ctx, c, *settingsgroup.BoolOf(changed, "history_enabled"))
		},
	})
}

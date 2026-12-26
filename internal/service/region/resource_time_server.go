package region

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmregion "github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// NewTimeServerResource returns the synology_time_server resource.
func NewTimeServerResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "time_server",
		Group:       "time_server",
		Kind:        "NTP service",
		Description: "DSM as an NTP server for other devices (Control Panel > Regional Options > NTP Service).",
		Settings: []settingsgroup.Setting{
			{Name: "enabled", Kind: settingsgroup.Bool, Description: "Whether DSM serves time to other devices over NTP (UDP port 123)."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			enabled, err := dsmregion.GetTimeServer(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.BoolValue(v, "enabled", enabled)

			return v, nil
		},
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			if on := settingsgroup.BoolOf(changed, "enabled"); on != nil {
				return dsmregion.SetTimeServer(ctx, c, *on)
			}

			return nil
		},
	})
}

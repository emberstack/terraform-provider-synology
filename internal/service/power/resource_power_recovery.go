package power

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmpower "github.com/emberstack/terraform-provider-synology/internal/dsm/power"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// NewPowerRecoveryResource returns the synology_power_recovery resource.
func NewPowerRecoveryResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "power_recovery",
		Group:    "power_recovery",
		Kind:     "power recovery setting",
		Description: "Power recovery (Control Panel > Hardware & Power > General). Wake-on-LAN is not managed: a write sends DSM's " +
			"Wake-on-LAN switches back as they are.",
		Settings: []settingsgroup.Setting{
			{Name: "restore_power", Kind: settingsgroup.Bool, Description: "Whether DSM starts again by itself when power returns after a power failure."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			r, err := dsmpower.GetRecovery(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.SetSnapshot(v, r)
			settingsgroup.BoolValue(v, "restore_power", r.RestorePower)

			return v, nil
		},
		// The Wake-on-LAN switches DSM has go back with the write, as DSM's
		// form sends them.
		Send: func(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
			if on := settingsgroup.BoolOf(changed, "restore_power"); on != nil {
				return dsmpower.SetRecovery(ctx, c, *on, settingsgroup.SnapshotOf[dsmpower.Recovery](current))
			}

			return nil
		},
	})
}

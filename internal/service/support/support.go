// Package support holds synology_support_access: what lets Synology reach the
// DSM or receive data from it.
package support

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmsupport "github.com/emberstack/terraform-provider-synology/internal/dsm/support"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{NewSupportAccessResource},
}

// NewSupportAccessResource returns the synology_support_access resource.
func NewSupportAccessResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "support_access",
		Group:    "support_access",
		Kind:     "support access settings",
		Description: "Access for Synology support and device analytics (Support Center > Support Services, and Control Panel > " +
			"Info Center > Device Analytics). Meant as a hardening baseline: set all three to false. Turning one on opens the DSM " +
			"to Synology or sends data off it, and fast support needs a Synology account signed in to DSM. Support Center's " +
			"debug switches are not managed.",
		Settings: []settingsgroup.Setting{
			{Name: "remote_support_enabled", Kind: settingsgroup.Bool, Description: "Whether Synology support may sign in to this DSM through the remote support channel."},
			{Name: "fast_support", Kind: settingsgroup.Bool, Description: "Whether Synology support may collect system information for faster support."},
			{Name: "device_analytics", Kind: settingsgroup.Bool, Description: "Whether DSM sends anonymous usage statistics to Synology."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			a, err := dsmsupport.GetAccess(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.BoolValue(v, "remote_support_enabled", a.RemoteSupport)
			settingsgroup.BoolValue(v, "fast_support", a.FastSupport)
			settingsgroup.BoolValue(v, "device_analytics", a.DeviceAnalytics)

			return v, nil
		},
		// Each switch is its own API: only the changed ones are written.
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			if b := settingsgroup.BoolOf(changed, "remote_support_enabled"); b != nil {
				if err := dsmsupport.SetRemoteSupport(ctx, c, *b); err != nil {
					return err
				}
			}

			if b := settingsgroup.BoolOf(changed, "fast_support"); b != nil {
				if err := dsmsupport.SetFastSupport(ctx, c, *b); err != nil {
					return err
				}
			}

			if b := settingsgroup.BoolOf(changed, "device_analytics"); b != nil {
				return dsmsupport.SetDeviceAnalytics(ctx, c, *b)
			}

			return nil
		},
	})
}

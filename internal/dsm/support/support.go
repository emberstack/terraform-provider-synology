package support

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Access is what lets Synology reach the DSM or receive data from it. A nil
// field is one DSM did not return.
type Access struct {
	// RemoteSupport is the remote support channel Synology support signs in
	// through.
	RemoteSupport *bool
	// FastSupport lets Synology support collect diagnostics.
	FastSupport *bool
	// DeviceAnalytics sends usage statistics to Synology.
	DeviceAnalytics *bool
}

// GetAccess reads the three switches.
func GetAccess(ctx context.Context, c *client.Client) (Access, error) {
	var service, form, collect dsm.Object

	if err := c.Call(ctx, MethodServiceGet, client.Params{}, &service); err != nil {
		return Access{}, err
	}

	if err := c.Call(ctx, MethodFormGet, client.Params{}, &form); err != nil {
		return Access{}, err
	}

	if err := c.Call(ctx, MethodDataCollectGet, client.Params{}, &collect); err != nil {
		return Access{}, err
	}

	return Access{
		RemoteSupport:   form.Bool("enable_support_channel"),
		FastSupport:     service.Bool("fast_support"),
		DeviceAnalytics: collect.Bool("enable"),
	}, nil
}

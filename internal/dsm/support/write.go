package support

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// SetRemoteSupport turns the remote support channel on or off. The debug
// switches of the same API are not sent, and DSM keeps them.
func SetRemoteSupport(ctx context.Context, c *client.Client, enabled bool) error {
	return c.Call(ctx, MethodFormSet, client.Params{"enable_support_channel": enabled}, nil)
}

// SetFastSupport turns fast support on or off.
func SetFastSupport(ctx context.Context, c *client.Client, enabled bool) error {
	return c.Call(ctx, MethodServiceSet, client.Params{"fast_support": enabled}, nil)
}

// SetDeviceAnalytics turns device analytics on or off.
func SetDeviceAnalytics(ctx context.Context, c *client.Client, enabled bool) error {
	return c.Call(ctx, MethodDataCollectSet, client.Params{"enable": enabled}, nil)
}

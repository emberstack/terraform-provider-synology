package provider

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/systeminfo"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// identify reads which NAS c reaches, for the NAS binding: DSM's model and
// serial number from SYNO.Core.System info.
func identify(c *client.Client) kit.NASIdentity {
	return func(ctx context.Context) (string, string, error) {
		info, err := systeminfo.Read(ctx, c)
		if err != nil {
			return "", "", err
		}

		var model, serial string
		if info.Model != nil {
			model = *info.Model
		}

		if info.Serial != nil {
			serial = *info.Serial
		}

		return model, serial, nil
	}
}

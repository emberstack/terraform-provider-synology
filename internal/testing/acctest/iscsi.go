package acctest

import (
	"context"
	"errors"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
)

// unsupported reports an API the DSM does not offer, as when SAN Manager's
// service is missing: such a DSM has none of its objects.
func unsupported(err error) bool {
	var u *client.UnsupportedAPIError
	return errors.As(err, &u)
}

// ISCSITargets are iSCSI targets. They present LUNs, so ISCSILUNs sweeps them
// first.
var ISCSITargets = Kind{
	Name: "iSCSI target",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		names, err := dsmiscsi.TargetNames(ctx, c)
		if unsupported(err) {
			return nil, nil
		}

		return names, err
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		t, found, err := dsmiscsi.FindTarget(ctx, c, name)
		if err != nil || !found {
			return err
		}

		return dsmiscsi.DeleteTarget(ctx, c, t.ID)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmiscsi.FindTarget(ctx, c, name)
		return found, err
	},
}

// ISCSILUNs are iSCSI LUNs. A deleted LUN stays listed while DSM deletes it,
// so it counts as there until it is unlisted.
var ISCSILUNs = Kind{
	Name: "iSCSI LUN",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		names, err := dsmiscsi.LUNNames(ctx, c)
		if unsupported(err) {
			return nil, nil
		}

		return names, err
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		l, found, err := dsmiscsi.FindLUN(ctx, c, name)
		if err != nil || !found || l.Deleting() {
			return err
		}

		return dsmiscsi.DeleteLUN(ctx, c, l.UUID)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmiscsi.FindLUN(ctx, c, name)
		return found, err
	},
	Before: []Kind{ISCSITargets},
}

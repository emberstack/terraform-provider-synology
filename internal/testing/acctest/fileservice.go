package acctest

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

// RsyncAccounts are rsync accounts, named after their users. Pass it to Setup
// before Users, so accounts go before the users they belong to.
var RsyncAccounts = Kind{
	Name:   "rsync account",
	Names:  dsmfileservice.RsyncAccountNames,
	Delete: dsmfileservice.DeleteRsyncAccount,
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmfileservice.FindRsyncAccount(ctx, c, name)
		return found, err
	},
}

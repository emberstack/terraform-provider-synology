package share

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// EmptyRecycleBin starts emptying one shared folder's recycle bin. DSM does
// the work in the background; RecycleBinCleaning reports when it is done.
// The request always names the folder: without one, DSM empties every
// shared folder's recycle bin.
func EmptyRecycleBin(ctx context.Context, c *client.Client, share string) error {
	if share == "" {
		return &client.RequestError{API: MethodRecycleBinStart.API, Method: MethodRecycleBinStart.Name, What: "no shared folder named"}
	}

	return c.Call(ctx, MethodRecycleBinStart, client.Params{"id": share}, nil)
}

// RecycleBinCleaning reports whether DSM is emptying any recycle bin: the
// flag is global, not per shared folder.
func RecycleBinCleaning(ctx context.Context, c *client.Client) (bool, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodRecycleBinGet, client.Params{}, &data); err != nil {
		return false, err
	}

	cleaning := data.Bool("is_cleaning")
	if cleaning == nil {
		return false, &client.UnexpectedReplyError{API: MethodRecycleBinGet.API, Method: MethodRecycleBinGet.Name, What: "the reply has no is_cleaning"}
	}

	return *cleaning, nil
}

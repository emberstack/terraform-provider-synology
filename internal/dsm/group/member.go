package group

import (
	"context"
	"encoding/json"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
)

// busyWaits are the pauses before a members list DSM answered with CodeBusy
// is asked again: about 30 s in all.
var busyWaits = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second, 5 * time.Second, 5 * time.Second}

// Members returns the names of the local users in the group, from a complete
// list. A group DSM does not have answers CodeNotFound.
func Members(ctx context.Context, c *client.Client, name string) ([]string, error) {
	var data json.RawMessage

	// DSM answers CodeBusy while it applies a change to local accounts, such
	// as a user created in parallel; a read is asked again.
	err := c.Call(ctx, MethodMemberList, client.Params{"group": name, "ingroup": true, "offset": 0, "limit": -1}, &data)
	for _, wait := range busyWaits {
		if client.ErrorCode(err) != CodeBusy {
			break
		}

		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(wait):
		}

		err = c.Call(ctx, MethodMemberList, client.Params{"group": name, "ingroup": true, "offset": 0, "limit": -1}, &data)
	}

	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodMemberList, data, "users")
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(items))
	for _, item := range items {
		n := item.String("name")
		if n == nil {
			return nil, &client.UnexpectedReplyError{API: MethodMemberList.API, Method: MethodMemberList.Name, What: "a member is listed without a name"}
		}

		names = append(names, *n)
	}

	return names, nil
}

// ChangeMembers adds and removes members of a group in one call. DSM ignores
// names that are no user, so callers check them against the user list first.
func ChangeMembers(ctx context.Context, c *client.Client, name string, add, remove []string) error {
	if add == nil {
		add = []string{}
	}

	if remove == nil {
		remove = []string{}
	}

	defer dsm.Serialize(c, user.AccountsLock)()

	return c.Call(ctx, MethodMemberChange, client.Params{"group": name, "add_member": add, "remove_member": remove}, nil)
}

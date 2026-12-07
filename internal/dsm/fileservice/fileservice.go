package fileservice

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Get reads a setting group. A reply without an object is an error.
func Get(ctx context.Context, c *client.Client, g Group) (dsm.Object, error) {
	var data json.RawMessage

	if err := c.Call(ctx, g.Get, maps.Clone(g.Fixed), &data); err != nil {
		return nil, err
	}

	var o dsm.Object
	if len(bytes.TrimSpace(data)) == 0 || json.Unmarshal(data, &o) != nil || o == nil {
		return nil, &client.UnexpectedReplyError{API: g.Get.API, Method: g.Get.Name, What: "the reply is not an object"}
	}

	return o, nil
}

// Set writes params to a setting group, with the group's fixed parameters.
func Set(ctx context.Context, c *client.Client, g Group, params map[string]any) error {
	p := client.Params{}
	maps.Copy(p, g.Fixed)
	maps.Copy(p, params)

	return c.Call(ctx, g.Set, p, nil)
}

// Lock holds the in-process lock of a setting group's API, or of a key two
// groups share, until the returned function is called.
func Lock(c *client.Client, key string) func() {
	return dsm.Serialize(c, key)
}

// FTPShares lists the shared folders anonymous FTP users may be confined
// to, sorted.
func FTPShares(ctx context.Context, c *client.Client) ([]string, error) {
	var data struct {
		Shares *[]string `json:"share"`
	}

	if err := c.Call(ctx, MethodFTPShares, client.Params{}, &data); err != nil {
		return nil, err
	}

	if data.Shares == nil {
		return nil, &client.UnexpectedReplyError{API: APIFTPSecurity, Method: "list_ftp_share", What: "the reply has no share array"}
	}

	out := slices.Clone(*data.Shares)
	slices.Sort(out)

	return out, nil
}

// RsyncAccount is one rsync account: a DSM user allowed to use the rsync
// service with a password of its own.
type RsyncAccount struct {
	Name        string
	Description *string
}

// RsyncAccounts lists the rsync accounts, sorted by name. The list has no
// total; DSM answers the whole list.
func RsyncAccounts(ctx context.Context, c *client.Client) ([]RsyncAccount, error) {
	var data struct {
		Accounts *[]dsm.Object `json:"account_list"`
	}

	if err := c.Call(ctx, MethodRsyncAccountList, client.Params{}, &data); err != nil {
		return nil, err
	}

	if data.Accounts == nil {
		return nil, &client.UnexpectedReplyError{API: APIRsyncAccount, Method: "list", What: "the reply has no account_list array"}
	}

	out := make([]RsyncAccount, 0, len(*data.Accounts))
	for _, o := range *data.Accounts {
		name := o.String("name")
		if o == nil || name == nil || *name == "" {
			return nil, &client.UnexpectedReplyError{API: APIRsyncAccount, Method: "list", What: "an account lacks its name"}
		}

		out = append(out, RsyncAccount{Name: *name, Description: o.String("description")})
	}

	slices.SortFunc(out, func(a, b RsyncAccount) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// FindRsyncAccount returns the account of the user named exactly name.
func FindRsyncAccount(ctx context.Context, c *client.Client, name string) (RsyncAccount, bool, error) {
	accounts, err := RsyncAccounts(ctx, c)
	if err != nil {
		return RsyncAccount{}, false, err
	}

	for _, a := range accounts {
		if a.Name == name {
			return a, true, nil
		}
	}

	return RsyncAccount{}, false, nil
}

// RsyncAccountNames lists the names of every rsync account.
func RsyncAccountNames(ctx context.Context, c *client.Client) ([]string, error) {
	accounts, err := RsyncAccounts(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(accounts))
	for _, a := range accounts {
		names = append(names, a.Name)
	}

	return names, nil
}

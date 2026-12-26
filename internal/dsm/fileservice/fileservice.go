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

// The groups that are whole lists (FTPChroot, MSDFS, TimeMachine's shared
// folders) are written whole, so an entry the caller does not know is
// removed. Their replies are therefore read strictly: an entry that cannot be
// read is an error, never an empty or shorter list. A reply without the list
// is an error for TimeMachineShares; ChrootRules and DFSLinks return nil for
// it, which a caller must not take for an empty list.

// hasRules reports whether o holds rules other than null.
func hasRules(o dsm.Object) bool {
	raw := bytes.TrimSpace(o["rules"])
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

// ChrootRule confines a user or a group to a folder.
type ChrootRule struct {
	// Type is "user" or "group".
	Type string
	Name string
	// Path is /home or /<shared folder>.
	Path string
}

// ChrootRules returns the ordered rules of o, DSM's reply to FTPChroot.Get,
// or nil when the reply has no list.
func ChrootRules(o dsm.Object) ([]ChrootRule, error) {
	if !hasRules(o) {
		return nil, nil
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: APIFTPChroot, Method: FTPChroot.Get.Name, What: what}
	}

	data, err := json.Marshal(o)
	if err != nil {
		return nil, unexpected("the reply is not an object")
	}

	items, err := dsm.DecodeList(FTPChroot.Get, data, "rules")
	if err != nil {
		return nil, err
	}

	out := make([]ChrootRule, 0, len(items))

	for _, item := range items {
		typ, name, path := item.String("type"), item.String("name"), item.String("path")
		if typ == nil || name == nil || path == nil {
			return nil, unexpected("a rule lacks its type, name or path")
		}

		if *typ != "user" && *typ != "group" {
			return nil, unexpected("a rule is for neither a user nor a group")
		}

		out = append(out, ChrootRule{Type: *typ, Name: *name, Path: *path})
	}

	return out, nil
}

// DFSLink refers SMB clients that open Folder/Name to a shared folder on
// another server.
type DFSLink struct {
	// Folder is a NAS path.
	Folder string
	Name   string
	// Source is \\server\share.
	Source  string
	Enabled bool
}

// DFSLinks returns the links of o, DSM's reply to MSDFS.Get, which has no
// total, or nil when the reply has no list.
func DFSLinks(o dsm.Object) ([]DFSLink, error) {
	if !hasRules(o) {
		return nil, nil
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: APIMSDFS, Method: MSDFS.Get.Name, What: what}
	}

	var items []dsm.Object
	if err := json.Unmarshal(o["rules"], &items); err != nil {
		return nil, unexpected("the reply's rules is not an array of objects")
	}

	out := make([]DFSLink, 0, len(items))

	for _, item := range items {
		folder, name, source, enabled := item.String("link_to"), item.String("link_name"), item.String("source_folder"), item.Bool("enabled")
		if folder == nil || name == nil || source == nil || enabled == nil {
			return nil, unexpected("a link lacks its link_to, link_name, source_folder or enabled")
		}

		out = append(out, DFSLink{Folder: *folder, Name: *name, Source: *source, Enabled: *enabled})
	}

	return out, nil
}

// TimeMachineShares returns the shared folders of o, DSM's reply to
// TimeMachine.Get, that Macs may back up to.
func TimeMachineShares(o dsm.Object) ([]string, error) {
	// A null in the array decodes to a nil pointer, not to an empty name.
	var items []*string
	if err := json.Unmarshal(o["time_machine_shares"], &items); err != nil || items == nil || slices.Contains(items, nil) {
		return nil, &client.UnexpectedReplyError{
			API: APIServiceDiscovery, Method: TimeMachine.Get.Name, What: "the reply has no time_machine_shares array of names",
		}
	}

	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, *item)
	}

	return out, nil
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

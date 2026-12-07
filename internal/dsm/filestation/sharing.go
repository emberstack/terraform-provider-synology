package filestation

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Protection types of a sharing link.
const (
	ProtectNone     = "none"
	ProtectPassword = "password"
	ProtectUser     = "user"
)

// FileStationLinks is the project_name of links File Station makes, as
// opposed to file requests and links of other applications.
const FileStationLinks = "SYNO.SDS.App.FileStation3.Instance"

// Link is one sharing link. ID and Path are always set; other fields DSM did
// not return are nil. The ID is the last segment of URL: anyone who has it can
// open a link without protection.
type Link struct {
	ID   string
	Path string
	URL  *string
	// Project names the application the link belongs to, such as
	// FileStationLinks; file requests have another.
	Project     *string
	Protect     *string
	HasPassword *bool
	Users       []string
	Groups      []string
	// DateAvailable and DateExpired are "YYYY-MM-DD HH:MM:SS" in DSM's local
	// time, or empty for none.
	DateAvailable *string
	DateExpired   *string
	// ExpireTimes is how many accesses the link allows; 0 is unlimited.
	ExpireTimes *int64
	// Status is valid, expired, broken or inactive.
	Status   *string
	IsFolder *bool
	Owner    *string
}

// LinkSettings are the fields of a link the provider writes. Every create and
// edit carries all of them: DSM resets the dates and the access limit an edit
// leaves out.
type LinkSettings struct {
	Protect       string
	Users         []string
	Groups        []string
	DateAvailable string
	DateExpired   string
	ExpireTimes   int64
}

func (s LinkSettings) params() client.Params {
	users, groups := s.Users, s.Groups
	if users == nil {
		users = []string{}
	}

	if groups == nil {
		groups = []string{}
	}

	return client.Params{
		"protect_type": s.Protect, "protect_users": users, "protect_groups": groups,
		"date_available": s.DateAvailable, "date_expired": s.DateExpired, "expire_times": s.ExpireTimes,
	}
}

// decodeLink reads one link of a reply of m, registering its id with the
// write guard under its shared folder's name.
func decodeLink(c *client.Client, m client.Method, o dsm.Object) (Link, error) {
	id, p := o.String("id"), o.String("path")
	if id == nil || *id == "" || p == nil || client.CheckNASPath(*p) != "" {
		return Link{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "a sharing link lacks its id or path"}
	}

	c.SeeID(SharingScope, *id, client.NASPathSegments(*p)[0])

	l := Link{
		ID: *id, Path: *p, URL: o.String("url"), Project: o.String("project_name"), Protect: o.String("protect_type"),
		HasPassword: o.Bool("has_password"), DateAvailable: o.String("date_available"), DateExpired: o.String("date_expired"),
		ExpireTimes: o.Int("expire_times"), Status: o.String("status"), IsFolder: o.Bool("isFolder"), Owner: o.String("link_owner"),
	}

	for key, into := range map[string]*[]string{"protect_users": &l.Users, "protect_groups": &l.Groups} {
		if raw, ok := o[key]; ok {
			if err := json.Unmarshal(raw, into); err != nil {
				return Link{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "a sharing link's " + key + " is not a list of names"}
			}
		}
	}

	return l, nil
}

// ListLinks returns every sharing link and file request on DSM. The list is
// complete: it is read without a filter, which is the only way DSM's total
// counts what it returns.
func ListLinks(ctx context.Context, c *client.Client) ([]Link, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, MethodSharingList, client.Params{"offset": 0, "limit": -1}, &raw); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodSharingList, raw, "links")
	if err != nil {
		return nil, err
	}

	out := make([]Link, 0, len(items))

	for _, o := range items {
		l, err := decodeLink(c, MethodSharingList, o)
		if err != nil {
			return nil, err
		}

		out = append(out, l)
	}

	return out, nil
}

// FindLink returns the link with id, from the complete list.
func FindLink(ctx context.Context, c *client.Client, id string) (Link, bool, error) {
	links, err := ListLinks(ctx, c)
	if err != nil {
		return Link{}, false, err
	}

	for _, l := range links {
		if l.ID == id {
			return l, true, nil
		}
	}

	return Link{}, false, nil
}

// CreateLink creates a sharing link for the file or folder p with settings s,
// and the password when the link is password-protected. It returns the link
// DSM made.
func CreateLink(ctx context.Context, c *client.Client, p string, s LinkSettings, password client.Secret) (Link, error) {
	params := s.params()
	params["path"] = []string{p}

	if !password.IsZero() {
		params["password"] = password
	}

	var data struct {
		Links []dsm.Object `json:"links"`
	}

	if err := c.Call(ctx, MethodSharingCreate, params, &data); err != nil {
		return Link{}, err
	}

	if len(data.Links) != 1 || data.Links[0] == nil {
		return Link{}, &client.UnexpectedReplyError{API: MethodSharingCreate.API, Method: MethodSharingCreate.Name, What: "the reply does not hold exactly one link"}
	}

	if _, failed := data.Links[0]["error"]; failed {
		return Link{}, &client.UnexpectedReplyError{API: MethodSharingCreate.API, Method: MethodSharingCreate.Name, What: "DSM reported an error for the link"}
	}

	return decodeLink(c, MethodSharingCreate, data.Links[0])
}

// EditLink writes every setting of the link id, and the password when given.
// DSM answers success for an id it does not have, so callers check the link
// exists first and read it back after.
func EditLink(ctx context.Context, c *client.Client, id string, s LinkSettings, password client.Secret) error {
	params := s.params()
	params["id"] = []string{id}

	if !password.IsZero() {
		params["password"] = password
	}

	return c.Call(ctx, MethodSharingEdit, params, nil)
}

// DeleteLink deletes the link id. DSM answers CodeBadParameter for an id it
// does not have.
func DeleteLink(ctx context.Context, c *client.Client, id string) error {
	return c.Call(ctx, MethodSharingDelete, client.Params{"id": []string{id}}, nil)
}

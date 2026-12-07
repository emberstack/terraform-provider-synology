package quota

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Kind is whose quota: a local user's or a local group's.
type Kind string

const (
	User  Kind = "user"
	Group Kind = "group"
)

// listKey is the reply's and the write's list parameter for k.
func (k Kind) listKey() string {
	if k == Group {
		return "group_quota"
	}

	return "user_quota"
}

// Row is one shared folder's quota for a principal. Fields DSM did not return
// are nil.
type Row struct {
	// Volume is the volume the shared folder lives on.
	Volume *string
	// Share is the shared folder's name.
	Share *string
	// LimitMB is the principal's quota in MB; 0 means no limit.
	LimitMB *int64
	// GroupLimitMB is, for a user, the limit its groups give it, in MB.
	GroupLimitMB *int64
	// UsedMB is, for a user, the space it uses there, in MB.
	UsedMB *float64
	// QuotaStatus is the volume's quota status: v1, v2 or incompatible.
	QuotaStatus *string
}

// Get returns every shared-folder quota row of a user or group, in DSM's
// order. A principal DSM does not have answers CodeNoPrincipal.
func Get(ctx context.Context, c *client.Client, kind Kind, name string) ([]Row, error) {
	params := client.Params{"name": name, "support_share_quota": true}
	if kind == Group {
		params["subject_type"] = "group"
	}

	var data map[string]json.RawMessage
	if err := c.Call(ctx, MethodGet, params, &data); err != nil {
		return nil, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: what}
	}

	raw, ok := data[kind.listKey()]
	if !ok {
		return nil, unexpected("the reply has no " + kind.listKey())
	}

	volumes, err := dsm.DecodeArray(MethodGet, raw)
	if err != nil {
		return nil, err
	}

	var rows []Row

	for _, v := range volumes {
		shares, ok := v["shares"]
		if !ok {
			continue
		}

		items, err := dsm.DecodeArray(MethodGet, shares)
		if err != nil {
			return nil, err
		}

		for _, item := range items {
			if item.String("name") == nil || item.Int("quota") == nil {
				return nil, unexpected("a quota row lacks its shared folder or quota")
			}

			rows = append(rows, Row{
				Volume:       v.String("volume"),
				Share:        item.String("name"),
				LimitMB:      item.Int("quota"),
				GroupLimitMB: item.Int("group_limit"),
				UsedMB:       float(item, "used"),
				QuotaStatus:  v.String("quota_status"),
			})
		}
	}

	return rows, nil
}

// Find returns the row for one shared folder, or found=false when DSM lists
// none for it.
func Find(ctx context.Context, c *client.Client, kind Kind, name, share string) (Row, bool, error) {
	rows, err := Get(ctx, c, kind, name)
	if err != nil {
		return Row{}, false, err
	}

	for _, r := range rows {
		if *r.Share == share {
			return r, true, nil
		}
	}

	return Row{}, false, nil
}

func float(o dsm.Object, key string) *float64 {
	raw, ok := o[key]
	if !ok || string(raw) == "null" {
		return nil
	}

	var f float64
	if json.Unmarshal(raw, &f) != nil {
		return nil
	}

	return &f
}

// Set sets a principal's quota on one shared folder, in MB; 0 removes it.
// DSM merges the entry into the principal's other rows, so the writes of one
// principal are serialised: two resources of one user on two shared folders
// never send their sets at once. Names are compared without case, as DSM
// compares them.
func Set(ctx context.Context, c *client.Client, kind Kind, name, share string, limitMB int64) error {
	defer dsm.Serialize(c, api+"/"+string(kind)+"/"+strings.ToLower(name))()

	m := MethodSetUser
	if kind == Group {
		m = MethodSetGroup
	}

	return c.Call(ctx, m, client.Params{
		"name":         name,
		kind.listKey(): []map[string]any{{"share": share, "quota": limitMB}},
	}, nil)
}

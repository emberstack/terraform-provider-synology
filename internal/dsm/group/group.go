package group

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Group is one local group. Fields DSM did not return are nil.
type Group struct {
	Name        *string
	GID         *int64
	Description *string
}

// BuiltIn lists the groups DSM itself relies on. The provider never deletes
// them.
var BuiltIn = map[string]bool{
	"administrators": true,
	"users":          true,
	"http":           true,
}

// List returns every local group with its gid: one list call for the names,
// then one get call for all of them.
func List(ctx context.Context, c *client.Client) ([]Group, error) {
	names, descriptions, err := list(ctx, c)
	if err != nil {
		return nil, err
	}

	if len(names) == 0 {
		return nil, nil
	}

	got, err := get(ctx, c, names)
	if err != nil {
		return nil, err
	}

	groups := make([]Group, 0, len(names))
	for _, name := range names {
		g := Group{Name: &name, Description: descriptions[name]}
		if detail, ok := got[name]; ok {
			g.GID = detail.GID
		}

		groups = append(groups, g)
	}

	return groups, nil
}

// Find returns the group named exactly name, or found=false when the complete
// list does not contain it. Absence is decided by the list only, never by an
// error from get.
func Find(ctx context.Context, c *client.Client, name string) (Group, bool, error) {
	names, _, err := list(ctx, c)
	if err != nil {
		return Group{}, false, err
	}

	found := false
	for _, n := range names {
		if n == name {
			found = true
			break
		}
	}

	if !found {
		return Group{}, false, nil
	}

	got, err := get(ctx, c, []string{name})
	if err != nil {
		return Group{}, false, err
	}

	g, ok := got[name]
	if !ok || g.GID == nil {
		return Group{}, false, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "DSM lists the group but get returns no gid for it"}
	}

	return g, true, nil
}

// Names returns every local group name.
func Names(ctx context.Context, c *client.Client) ([]string, error) {
	names, _, err := list(ctx, c)

	return names, err
}

// list returns the names and descriptions of every local group.
func list(ctx context.Context, c *client.Client) ([]string, map[string]*string, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodList, client.Params{"offset": 0, "limit": -1, "type": "local"}, &data)
	if err != nil {
		return nil, nil, err
	}

	items, err := dsm.DecodeList(MethodList, data, "groups")
	if err != nil {
		return nil, nil, err
	}

	names := make([]string, 0, len(items))
	descriptions := make(map[string]*string, len(items))

	for _, item := range items {
		if name := item.String("name"); name != nil {
			names = append(names, *name)
			descriptions[*name] = item.String("description")
		}
	}

	return names, descriptions, nil
}

// get reads the named groups. Names DSM does not know are missing from the
// result.
func get(ctx context.Context, c *client.Client, names []string) (map[string]Group, error) {
	var data struct {
		Groups []dsm.Object `json:"groups"`
	}

	if err := c.Call(ctx, MethodGet, client.Params{"name": names}, &data); err != nil {
		return nil, err
	}

	if data.Groups == nil {
		return nil, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply has no groups array"}
	}

	out := make(map[string]Group, len(data.Groups))
	for _, item := range data.Groups {
		if name := item.String("name"); name != nil {
			out[*name] = Group{Name: name, GID: item.Int("gid"), Description: item.String("description")}
		}
	}

	return out, nil
}

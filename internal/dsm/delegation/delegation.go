package delegation

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The principal types get and set take.
const (
	TypeUser  = "user"
	TypeGroup = "group"
)

// KnownRoles are the roles DSM 7.4.1 lists. DSM stores others too.
var KnownRoles = []string{"local_account", "directory_account", "shared_folder", "login", "system_monitoring", "service"}

// Roles returns the priv_id of every role DSM offers.
func Roles(ctx context.Context, c *client.Client) ([]string, error) {
	var data struct {
		Roles []dsm.Object `json:"roles"`
	}

	if err := c.Call(ctx, MethodRoleList, client.Params{}, &data); err != nil {
		return nil, err
	}

	if data.Roles == nil {
		return nil, &client.UnexpectedReplyError{API: MethodRoleList.API, Method: MethodRoleList.Name, What: "the reply has no roles array"}
	}

	ids := make([]string, 0, len(data.Roles))
	for _, r := range data.Roles {
		if id := r.String("priv_id"); id != nil {
			ids = append(ids, *id)
		}
	}

	return ids, nil
}

// Get returns the roles one principal holds, sorted. The principal must
// exist: DSM answers CodeReadFailed otherwise, which callers decide from the
// user or group list instead.
func Get(ctx context.Context, c *client.Client, principalType, name string) ([]string, error) {
	var data json.RawMessage
	if err := c.Call(ctx, MethodGet, client.Params{"type": principalType, "name": []string{name}}, &data); err != nil {
		return nil, err
	}

	var top dsm.Object
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply is not an object"}
	}

	raw, ok := top["privileges"]
	if !ok {
		return nil, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply has no privileges array"}
	}

	items, err := dsm.DecodeArray(MethodGet, raw)
	if err != nil {
		return nil, err
	}

	roles := make([]string, 0, len(items))
	for _, item := range items {
		id, state := item.String("priv_id"), item.String("state")
		if id == nil || state == nil {
			return nil, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "a privilege lacks priv_id or state"}
		}

		// One principal holds a role fully or not at all; "half" only
		// appears when get names several.
		if *state == "full" {
			roles = append(roles, *id)
		}
	}

	slices.Sort(roles)

	return roles, nil
}

// Set adds and removes roles of one principal in one call.
func Set(ctx context.Context, c *client.Client, principalType, name string, add, remove []string) error {
	if add == nil {
		add = []string{}
	}

	if remove == nil {
		remove = []string{}
	}

	// DSM keeps every principal's roles in one store.
	defer dsm.Serialize(c, api)()

	return c.Call(ctx, MethodSet, client.Params{"type": principalType, "name": []string{name}, "add_roles": add, "delete_roles": remove}, nil)
}

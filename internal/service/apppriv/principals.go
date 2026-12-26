package apppriv

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/principal"
)

// principals holds the IDs of DSM's local users and groups, by name.
type principals map[principalKey]int64

// readPrincipals reads the uid of every local user and the gid of every
// local group.
func readPrincipals(ctx context.Context, c *client.Client) (principals, error) {
	users, err := dsmuser.List(ctx, c)
	if err != nil {
		return nil, err
	}

	groups, err := dsmgroup.List(ctx, c)
	if err != nil {
		return nil, err
	}

	ids := principals{}

	for _, u := range users {
		if u.Name != nil && u.UID != nil {
			ids[principalKey{dsmapppriv.TypeUser, *u.Name}] = *u.UID
		}
	}

	for _, g := range groups {
		if g.Name != nil && g.GID != nil {
			ids[principalKey{dsmapppriv.TypeGroup, *g.Name}] = *g.GID
		}
	}

	return ids, nil
}

// boundIDs reads the IDs state binds the rules to; none for state written
// before they existed, or by an import.
func boundIDs(ctx context.Context, state appPrivilegesResourceModel, diags *diag.Diagnostics) principals {
	out := principals{}

	for _, m := range state.idMaps() {
		if !kit.Known(m.values) {
			continue
		}

		var byName map[string]int64
		diags.Append(m.values.ElementsAs(ctx, &byName, false)...)

		for name, id := range byName {
			out[principalKey{m.typ, name}] = id
		}
	}

	return out
}

// replacedPrincipals returns, sorted, the principals state binds to an ID
// DSM now lists under another: deleted and created again under the name.
func replacedPrincipals(bound, now principals) []string {
	var out []string

	for k, id := range bound {
		if have, ok := now[k]; ok && have != id {
			out = append(out, fmt.Sprintf("%s %q (%s %d, state has %d)", k.typ, k.name, principal.IDName(k.typ), have, id))
		}
	}

	sort.Strings(out)

	return out
}

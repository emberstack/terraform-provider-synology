package apppriv

import (
	"slices"
	"testing"

	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
)

// The everyone rule is a call of its own: before the others when it denies
// everyone or stops allowing everyone, after them otherwise, and never deleted.
func TestStepsToEveryone(t *testing.T) {
	t.Parallel()

	user := principalKey{dsmapppriv.TypeUser, "tfacc-u"}
	allow, deny := []string{dsmapppriv.AnyAddress}, []string{dsmapppriv.AnyAddress}
	address := []string{"192.0.2.1"}

	rule := func(k principalKey, allow, deny []string) dsmapppriv.Rule {
		return dsmapppriv.Rule{Type: k.typ, Name: k.name, AppID: "SYNO.FTP", AllowIP: allow, DenyIP: deny}
	}

	for _, tc := range []struct {
		what       string
		have, want policy
		order      []string
	}{
		{
			"denying everyone, allowing a user",
			policy{everyoneKey: rule(everyoneKey, allow, nil)},
			policy{everyoneKey: rule(everyoneKey, nil, deny), user: rule(user, allow, nil)},
			[]string{"everyone", "user"},
		},
		{
			"allowing everyone only some addresses, changing a user's deny to an address",
			policy{everyoneKey: rule(everyoneKey, allow, nil), user: rule(user, nil, deny)},
			policy{everyoneKey: rule(everyoneKey, address, nil), user: rule(user, address, nil)},
			[]string{"everyone", "user"},
		},
		{
			"allowing everyone, denying a user",
			policy{everyoneKey: rule(everyoneKey, nil, deny)},
			policy{everyoneKey: rule(everyoneKey, allow, nil), user: rule(user, nil, deny)},
			[]string{"user", "everyone"},
		},
		{
			"allowing everyone an address, removing a user's rule",
			policy{everyoneKey: rule(everyoneKey, nil, deny), user: rule(user, allow, nil)},
			policy{everyoneKey: rule(everyoneKey, address, nil)},
			[]string{"user", "everyone"},
		},
		{
			"the same everyone rule",
			policy{everyoneKey: rule(everyoneKey, allow, nil)},
			policy{everyoneKey: rule(everyoneKey, allow, nil), user: rule(user, nil, deny)},
			[]string{"user"},
		},
		{
			"an everyone rule only DSM has",
			policy{everyoneKey: rule(everyoneKey, allow, nil)},
			policy{},
			nil,
		},
	} {
		var order []string

		steps := tc.have.stepsTo(tc.want)
		for _, s := range steps {
			for _, r := range s.rules {
				order = append(order, r.Type)
			}
		}

		if !slices.Equal(order, tc.order) {
			t.Errorf("%s: wrote %v, want %v", tc.what, order, tc.order)
		}

		if len(steps) > 0 && !steps[len(steps)-1].after.equal(tc.want) {
			t.Errorf("%s: the last call leaves %v, want %v", tc.what, steps[len(steps)-1].after, tc.want)
		}
	}
}

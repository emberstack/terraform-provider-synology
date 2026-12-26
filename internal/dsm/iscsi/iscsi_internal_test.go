package iscsi

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// A mapping or a session list the provider cannot read is an error, never "no
// LUNs" or "no sessions"; one DSM leaves out reads as empty.
func TestTargetListsAreNotGuessed(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		target   string
		luns     []string
		sessions int
		lunsErr  bool
		sessErr  bool
	}{
		"absent":             {target: `{}`},
		"null":               {target: `{"mapped_luns": null, "connected_sessions": null}`},
		"empty":              {target: `{"mapped_luns": [], "connected_sessions": []}`},
		"sorted":             {target: `{"mapped_luns": [{"lun_uuid": "b"}, {"lun_uuid": "a", "mapping_index": 2}]}`, luns: []string{"a", "b"}},
		"sessions of any":    {target: `{"connected_sessions": [{}, "x"]}`, sessions: 2},
		"mapping an object":  {target: `{"mapped_luns": {"lun_uuid": "a"}}`, lunsErr: true},
		"mapping of strings": {target: `{"mapped_luns": ["a"]}`, lunsErr: true},
		"mapping without id": {target: `{"mapped_luns": [{"lun_uuid": "a"}, {"mapping_index": 2}]}`, lunsErr: true},
		"mapping with null":  {target: `{"mapped_luns": [null]}`, lunsErr: true},
		"sessions a number":  {target: `{"connected_sessions": 2}`, sessErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var o dsm.Object
			if err := json.Unmarshal([]byte(tc.target), &o); err != nil {
				t.Fatal(err)
			}

			luns, err := mappedLUNs(o)
			if (err != nil) != tc.lunsErr || !slices.Equal(luns, tc.luns) {
				t.Errorf("mappedLUNs = %v, %v; want %v, error %v", luns, err, tc.luns, tc.lunsErr)
			}

			sessions, err := connectedSessions(o)
			if (err != nil) != tc.sessErr || sessions != tc.sessions {
				t.Errorf("connectedSessions = %d, %v; want %d, error %v", sessions, err, tc.sessions, tc.sessErr)
			}
		})
	}
}

// The user names DSM keeps for a mode it does not use are not the target's.
func TestTargetUsersFollowTheMode(t *testing.T) {
	t.Parallel()

	user, mutual := "u", "m"

	mode := func(v int64) *int64 { return &v }

	for name, tc := range map[string]struct {
		authType         *int64
		chap, mutualCHAP *string
	}{
		"unknown":     {},
		"none":        {authType: mode(AuthNone)},
		"CHAP":        {authType: mode(AuthCHAP), chap: &user},
		"mutual CHAP": {authType: mode(AuthMutualCHAP), chap: &user, mutualCHAP: &mutual},
	} {
		target := Target{AuthType: tc.authType, User: &user, MutualUser: &mutual}
		if target.CHAPUser() != tc.chap || target.MutualCHAPUser() != tc.mutualCHAP {
			t.Errorf("%s: the users do not follow auth_type", name)
		}
	}
}

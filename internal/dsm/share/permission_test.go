package share

import (
	"encoding/json"
	"errors"
	"maps"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

func permissionsOf(users, groups Grants) Permissions {
	rows := func(g Grants) []PermissionRow {
		var out []PermissionRow
		for n, a := range g {
			out = append(out, PermissionRow{Name: n, Access: a})
		}

		return out
	}

	return Permissions{Rows: map[PrincipalType][]PermissionRow{LocalUser: rows(users), LocalGroup: rows(groups)}}
}

func TestPlanIsRestrictiveFirst(t *testing.T) {
	current := permissionsOf(
		Grants{"alice": AccessReadWrite, "bob": AccessDeny, "carol": AccessNone},
		Grants{"administrators": AccessReadWrite, "staff": AccessReadOnly, "guests": AccessNone},
	)

	desired := map[PrincipalType]Grants{
		LocalUser:  {"alice": AccessDeny, "carol": AccessReadOnly},                 // alice lowered, bob's deny removed, carol granted
		LocalGroup: {"administrators": AccessReadWrite, "guests": AccessReadWrite}, // staff removed, guests granted
	}

	steps := PlanPermissions(current, desired)

	want := []PermissionStep{
		{LocalUser, Grants{"alice": AccessDeny, "bob": AccessDeny}},
		{LocalGroup, Grants{"administrators": AccessReadWrite}},
		{LocalUser, Grants{"alice": AccessDeny, "carol": AccessReadOnly}},
		{LocalGroup, Grants{"administrators": AccessReadWrite, "guests": AccessReadWrite}},
	}

	if len(steps) != len(want) {
		t.Fatalf("steps = %+v, want %+v", steps, want)
	}

	for i := range want {
		if steps[i].Type != want[i].Type || !maps.Equal(steps[i].Target, want[i].Target) {
			t.Errorf("step %d = %+v, want %+v", i, steps[i], want[i])
		}
	}
}

func TestPlanSkipsUnchangedTypes(t *testing.T) {
	current := permissionsOf(Grants{"alice": AccessReadOnly}, Grants{"administrators": AccessReadWrite})

	steps := PlanPermissions(current, map[PrincipalType]Grants{
		LocalUser:  {"alice": AccessReadOnly},
		LocalGroup: {"administrators": AccessReadWrite},
	})
	if len(steps) != 0 {
		t.Fatalf("steps = %+v, want none", steps)
	}

	steps = PlanPermissions(current, map[PrincipalType]Grants{
		LocalUser:  {"alice": AccessReadWrite},
		LocalGroup: {"administrators": AccessReadWrite},
	})
	if len(steps) != 1 || steps[0].Type != LocalUser || steps[0].Target["alice"] != AccessReadWrite {
		t.Fatalf("steps = %+v, want one widening user step", steps)
	}
}

func TestPermissionsEqual(t *testing.T) {
	perms := permissionsOf(Grants{"alice": AccessReadOnly, "bob": AccessNone}, Grants{"staff": AccessDeny})

	if !perms.Equal(map[PrincipalType]Grants{LocalUser: {"alice": AccessReadOnly}, LocalGroup: {"staff": AccessDeny}}) {
		t.Error("the explicit permissions differ from themselves; a principal without one is not part of them")
	}

	for name, grants := range map[string]map[PrincipalType]Grants{
		"one more user":        {LocalUser: {"alice": AccessReadOnly, "bob": AccessReadOnly}, LocalGroup: {"staff": AccessDeny}},
		"another group access": {LocalUser: {"alice": AccessReadOnly}, LocalGroup: {"staff": AccessReadOnly}},
		"no groups":            {LocalUser: {"alice": AccessReadOnly}},
	} {
		if perms.Equal(grants) {
			t.Errorf("%s: equal", name)
		}
	}
}

// A custom row is named as one whatever its access flags are; a row that is not
// custom and sets two flags is a reply the provider does not understand.
func TestDecodeRowsWithTwoFlags(t *testing.T) {
	row := func(custom string) []dsm.Object {
		return []dsm.Object{{
			"name": json.RawMessage(`"alice"`), "is_custom": json.RawMessage(custom),
			"is_readonly": json.RawMessage(`true`), "is_writable": json.RawMessage(`true`), "is_deny": json.RawMessage(`false`),
		}}
	}

	_, err := decodeRows(row(`true`), "media", LocalUser)

	var custom *CustomPermissionError
	if !errors.As(err, &custom) {
		t.Fatalf("a custom row with two flags: %v, want a CustomPermissionError", err)
	}

	if want := (CustomPermissionError{Type: LocalUser, Name: "alice", Share: "media"}); *custom != want {
		t.Errorf("custom permission = %+v, want %+v", *custom, want)
	}

	_, err = decodeRows(row(`false`), "media", LocalUser)

	var unexpected *client.UnexpectedReplyError
	if !errors.As(err, &unexpected) {
		t.Errorf("a plain row with two flags: %v, want an UnexpectedReplyError", err)
	}
}

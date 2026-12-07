package share

import (
	"maps"
	"testing"
)

func snapshot(users, groups Grants) Permissions {
	rows := func(p Grants) []PermissionRow {
		var out []PermissionRow
		for n, a := range p {
			out = append(out, PermissionRow{Name: n, Access: a})
		}

		return out
	}

	return Permissions{Rows: map[PrincipalType][]PermissionRow{LocalUser: rows(users), LocalGroup: rows(groups)}}
}

func TestPlanIsRestrictiveFirst(t *testing.T) {
	current := snapshot(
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
	current := snapshot(Grants{"alice": AccessReadOnly}, Grants{"administrators": AccessReadWrite})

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

package share

import (
	"slices"
	"testing"
)

// TestSnapshotsNewestFirst: the names of one shared folder carry several zones
// once daylight saving, or its choice of local time, changed; they sort by the
// instant they name, and names of another form come last.
func TestSnapshotsNewestFirst(t *testing.T) {
	want := []string{
		"GMT+01-2026.12.05-10.00.00",
		"GMT+01-2026.10.25-02.10.00", // 01:10 GMT, after the clock went back
		"2026.10.25-01.00.00",
		"GMT+02-2026.10.25-02.50.00",    // 00:50 GMT
		"GMT-03:30-2026.10.24-21.10.00", // 00:40 GMT on the 25th
		"GMT-2026.10.24-23.00.00",
		"another form",
		"GMT+01-2026.13.99-10.00.00",
	}

	var snapshots []Snapshot
	for _, name := range slices.Sorted(slices.Values(want)) {
		snapshots = append(snapshots, Snapshot{Time: &name})
	}

	snapshots = append(snapshots, Snapshot{})
	slices.SortFunc(snapshots, newestFirst)

	for i, name := range want {
		if got := snapshots[i].Time; got == nil || *got != name {
			t.Fatalf("snapshot %d is not %s: %v", i, name, got)
		}
	}
}

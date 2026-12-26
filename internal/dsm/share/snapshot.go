package share

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Snapshot is one btrfs snapshot of a shared folder. Fields DSM did not
// return are nil.
type Snapshot struct {
	// Time is the snapshot's name: its time as DSM formats it, such as
	// GMT+01-2026.12.05-10.00.00.
	Time        *string
	Description *string
	Locked      *bool
	// Scheduled is set on a snapshot a schedule took.
	Scheduled *bool
}

// SnapshotSettings are a shared folder's snapshot settings.
type SnapshotSettings struct {
	// Browsing makes snapshots visible in the #snapshot folder.
	Browsing *bool
	// LocalTime names snapshots in local time instead of GMT.
	LocalTime *bool
}

// Snapshots lists a shared folder's snapshots, newest first, hidden ones left
// out, as DSM's own panel lists them. A missing shared folder answers CodeNotFound.
func Snapshots(ctx context.Context, c *client.Client, share string) ([]Snapshot, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodSnapshotList, client.Params{
		"name":       share,
		"offset":     0,
		"limit":      -1,
		"filter":     map[string]any{"attr": []string{"!hide==true"}},
		"additional": []string{"desc", "lock", "schedule_snapshot"},
	}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodSnapshotList, data, "snapshots")
	if err != nil {
		return nil, err
	}

	out := make([]Snapshot, 0, len(items))
	for _, item := range items {
		out = append(out, Snapshot{
			Time:        item.String("time"),
			Description: item.String("desc"),
			Locked:      item.Bool("lock"),
			Scheduled:   item.Bool("schedule_snapshot"),
		})
	}

	slices.SortFunc(out, newestFirst)

	return out, nil
}

// snapshotName is a snapshot's name: its time, after the zone it is written in,
// such as GMT+01 or GMT.
var snapshotName = regexp.MustCompile(`^(?:GMT(?:([+-])(\d{2}):?(\d{2})?)?-)?(\d{4}\.\d{2}\.\d{2}-\d{2}\.\d{2}\.\d{2})$`)

// takenAt is the instant a snapshot's name gives, or ok=false for a name of
// another form.
func (s Snapshot) takenAt() (at time.Time, ok bool) {
	if s.Time == nil {
		return time.Time{}, false
	}

	m := snapshotName.FindStringSubmatch(*s.Time)
	if m == nil {
		return time.Time{}, false
	}

	at, err := time.Parse("2006.01.02-15.04.05", m[4])
	if err != nil {
		return time.Time{}, false
	}

	// The groups are digits or empty, which reads as 0.
	hours, _ := strconv.Atoi(m[2])
	minutes, _ := strconv.Atoi(m[3])

	offset := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	if m[1] == "-" {
		offset = -offset
	}

	return at.Add(-offset), true
}

// newestFirst orders snapshots by the instant their names give: one shared folder
// holds names of several zones once daylight saving, or its choice of local time,
// changed. Names of another form come last, in descending order.
func newestFirst(a, b Snapshot) int {
	atA, okA := a.takenAt()
	atB, okB := b.takenAt()

	switch {
	case okA && okB && !atA.Equal(atB):
		return atB.Compare(atA)
	case okA && !okB:
		return -1
	case okB && !okA:
		return 1
	}

	name := func(s Snapshot) string {
		if s.Time == nil {
			return ""
		}

		return *s.Time
	}

	return strings.Compare(name(b), name(a))
}

// ReadSnapshotSettings reads a shared folder's snapshot settings.
func ReadSnapshotSettings(ctx context.Context, c *client.Client, share string) (SnapshotSettings, error) {
	var data dsm.Object

	err := c.Call(ctx, MethodSnapshotConf, client.Params{
		"name":          share,
		"sharesnapinfo": []string{"snapshot_local_time_format", "enable_snapshot_browsing"},
	}, &data)
	if err != nil {
		return SnapshotSettings{}, err
	}

	return SnapshotSettings{Browsing: data.Bool("enable_snapshot_browsing"), LocalTime: data.Bool("snapshot_local_time_format")}, nil
}

package share

import (
	"context"
	"encoding/json"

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

// SnapshotConf is a shared folder's snapshot settings.
type SnapshotConf struct {
	// Browsing makes snapshots visible in the #snapshot folder.
	Browsing *bool
	// LocalTime names snapshots in local time instead of GMT.
	LocalTime *bool
}

// Snapshots lists a shared folder's snapshots, hidden ones left out, as DSM's
// own panel lists them. A missing shared folder answers CodeNotFound.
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

	return out, nil
}

// SnapshotSettings reads a shared folder's snapshot settings.
func SnapshotSettings(ctx context.Context, c *client.Client, share string) (SnapshotConf, error) {
	var data dsm.Object

	err := c.Call(ctx, MethodSnapshotConf, client.Params{
		"name":          share,
		"sharesnapinfo": []string{"snapshot_local_time_format", "enable_snapshot_browsing"},
	}, &data)
	if err != nil {
		return SnapshotConf{}, err
	}

	return SnapshotConf{Browsing: data.Bool("enable_snapshot_browsing"), LocalTime: data.Bool("snapshot_local_time_format")}, nil
}

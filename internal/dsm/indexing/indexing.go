package indexing

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The media types DSM indexes.
const (
	TypePhoto = "photo"
	TypeMusic = "music"
	TypeVideo = "video"
)

// The schedule modes.
const (
	ModeAlways   = "always"
	ModeSchedule = "schedule"
)

// Folder is one indexed media folder. Path is always set.
type Folder struct {
	// Path is the folder's NAS path, such as /photo/2026.
	Path string
	Name string
	// Types are the media types indexed, sorted.
	Types []string
	// Default marks a folder DSM or a package indexes by itself.
	Default bool
	// Exists is false for a folder that is gone from the shared folder.
	Exists *bool
}

// GetFolders returns the indexed folders, in DSM's order.
func GetFolders(ctx context.Context, c *client.Client) ([]Folder, error) {
	var top dsm.Object
	if err := c.Call(ctx, MethodFolderGet, client.Params{}, &top); err != nil {
		return nil, err
	}

	raw, ok := top["folders"]
	if !ok {
		raw = json.RawMessage("null")
	}

	items, err := dsm.DecodeArray(MethodFolderGet, raw)
	if err != nil {
		return nil, err
	}

	folders := make([]Folder, 0, len(items))

	for _, o := range items {
		p := o.String("path")
		if p == nil || *p == "" {
			return nil, &client.UnexpectedReplyError{API: apiFolder, Method: MethodFolderGet.Name, What: "a folder lacks its path"}
		}

		f := Folder{Path: *p, Exists: o.Bool("exist"), Types: []string{}}

		if n := o.String("name"); n != nil {
			f.Name = *n
		}

		if d := o.Bool("default"); d != nil {
			f.Default = *d
		}

		if raw, ok := o["types"]; ok {
			_ = json.Unmarshal(raw, &f.Types)
		}

		slices.Sort(f.Types)
		folders = append(folders, f)
	}

	return folders, nil
}

// Schedule is when DSM indexes. A nil field is one DSM did not return.
type Schedule struct {
	// Mode is "always" or "schedule".
	Mode *string
	// Days are the days indexing runs, 0 (Sunday) to 6, sorted.
	Days []int64
	// StartHour is when indexing starts, 0-23.
	StartHour *int64
	// Duration is how many hours it runs.
	Duration *int64
}

// GetSchedule reads the indexing schedule.
func GetSchedule(ctx context.Context, c *client.Client) (Schedule, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodSchedulerGet, client.Params{}, &o); err != nil {
		return Schedule{}, err
	}

	s := Schedule{Mode: o.String("mode"), Duration: o.Int("duration"), Days: []int64{}}

	var week []bool
	if raw, ok := o["week"]; ok && json.Unmarshal(raw, &week) == nil {
		for i, on := range week {
			if on {
				s.Days = append(s.Days, int64(i))
			}
		}
	}

	var start dsm.Object
	if raw, ok := o["start"]; ok {
		_ = json.Unmarshal(raw, &start)
	}

	s.StartHour = start.Int("hour")

	return s, nil
}

// GetThumbnailQuality reads the thumbnail quality, "normal" or "high".
func GetThumbnailQuality(ctx context.Context, c *client.Client) (*string, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodThumbnailGet, client.Params{}, &o); err != nil {
		return nil, err
	}

	return o.String("thumbnail_quality"), nil
}

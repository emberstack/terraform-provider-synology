package indexing

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// SetFolders replaces the list of indexed folders with folders. The write
// guard sees only the paths a write sends, so the list DSM has is read first,
// and the folders the write would stop indexing go through the guard too: a
// write that drops a folder outside the prefixed shared folders is refused.
// The guard runs on what is sent before the read, so a refusal of the write
// itself, of a settings write on a DSM that allows none included, keeps its
// own reason.
func SetFolders(ctx context.Context, c *client.Client, folders []Folder) error {
	params := client.Params{"folders": folderList(folders)}
	if err := c.CheckWrite(MethodFolderSet, params); err != nil {
		return err
	}

	current, err := GetFolders(ctx, c)
	if err != nil {
		return err
	}

	var dropped []Folder

	for _, f := range current {
		if !slices.ContainsFunc(folders, func(w Folder) bool { return w.Path == f.Path }) {
			dropped = append(dropped, f)
		}
	}

	if len(dropped) > 0 {
		if err := c.CheckWrite(MethodFolderSet, client.Params{"folders": folderList(dropped)}); err != nil {
			var refused *client.RequestError
			if !errors.As(err, &refused) {
				return err
			}

			return &client.RequestError{API: refused.API, Method: refused.Method,
				What: "write guard: the write would stop indexing a folder it may not change: " + strings.TrimPrefix(refused.What, "write guard: ")}
		}
	}

	return c.Call(ctx, MethodFolderSet, params, nil)
}

// folderList is folders as IndexFolder set takes them.
func folderList(folders []Folder) []map[string]any {
	list := make([]map[string]any, 0, len(folders))

	for _, f := range folders {
		types := append([]string{}, f.Types...)
		list = append(list, map[string]any{"name": f.Name, "path": f.Path, "types": types, "default": f.Default})
	}

	return list
}

// SetSchedule writes the schedule. In "always" mode only the mode is sent;
// in "schedule" mode the days, start hour and duration travel with it.
func SetSchedule(ctx context.Context, c *client.Client, s Schedule) error {
	mode := ModeAlways
	if s.Mode != nil {
		mode = *s.Mode
	}

	if mode == ModeAlways {
		return c.Call(ctx, MethodSchedulerSet, client.Params{"mode": mode}, nil)
	}

	week := make([]bool, 7)
	for i := range week {
		week[i] = slices.Contains(s.Days, int64(i))
	}

	var start, duration int64
	if s.StartHour != nil {
		start = *s.StartHour
	}

	if s.Duration != nil {
		duration = *s.Duration
	}

	return c.Call(ctx, MethodSchedulerSet, client.Params{
		"mode": mode, "week": week, "start": map[string]any{"hour": start}, "duration": duration,
	}, nil)
}

// SetThumbnailQuality writes the thumbnail quality.
func SetThumbnailQuality(ctx context.Context, c *client.Client, quality string) error {
	return c.Call(ctx, MethodThumbnailSet, client.Params{"thumbnail_quality": quality}, nil)
}

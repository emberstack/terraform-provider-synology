package indexing

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// CheckFolders is why no list may be written that is built on folders, read
// from DSM, or nil. DSM takes the list only whole: an entry its reply gave
// without its name, types or default flag would be written back changed, and
// one that may be a default folder could be dropped.
func CheckFolders(folders []Folder) error {
	var missing []string

	for _, f := range folders {
		if len(f.Missing) > 0 {
			missing = append(missing, strings.Join(f.Missing, ", ")+" of "+f.Path)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	return &client.RequestError{API: apiFolder, Method: MethodFolderSet.Name,
		What: "DSM takes the indexed folders only as a whole list, but its reply lacks " + strings.Join(missing, "; ") + ". Nothing was sent"}
}

// SetFolders replaces the list of indexed folders with folders, unless
// CheckFolders refuses them. The write guard sees only the paths a write
// sends, so on a guarded client the list DSM has is read first, and a write
// that would stop indexing a folder outside the prefixed shared folders is
// refused.
func SetFolders(ctx context.Context, c *client.Client, folders []Folder) error {
	if err := CheckFolders(folders); err != nil {
		return err
	}

	params := client.Params{"folders": folderList(folders)}

	if c.WriteGuarded() {
		if err := checkDropped(ctx, c, folders, params); err != nil {
			return err
		}
	}

	return c.Call(ctx, MethodFolderSet, params, nil)
}

// checkDropped passes the folders that a set of folders, with params, would
// stop indexing through the write guard. The guard sees params first, before
// anything is read, so a refusal of the write itself keeps its own reason.
func checkDropped(ctx context.Context, c *client.Client, folders []Folder, params client.Params) error {
	if err := c.CheckWrite(MethodFolderSet, params); err != nil {
		return err
	}

	current, err := GetFolders(ctx, c)
	if err != nil {
		return err
	}

	dropped := slices.DeleteFunc(current, func(f Folder) bool {
		return slices.ContainsFunc(folders, func(w Folder) bool { return w.Path == f.Path })
	})
	if len(dropped) == 0 {
		return nil
	}

	err = c.CheckWrite(MethodFolderSet, client.Params{"folders": folderList(dropped)})

	var refused *client.RequestError
	if !errors.As(err, &refused) {
		return err
	}

	return &client.RequestError{API: refused.API, Method: refused.Method,
		What: "write guard: the write would stop indexing a folder it may not change: " + strings.TrimPrefix(refused.What, "write guard: ")}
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

// SetSchedule writes the schedule. In "always" mode only the mode is sent,
// and DSM keeps the days and hours it has; in "schedule" mode they travel
// with it. A nil field is left out, not sent as zero.
func SetSchedule(ctx context.Context, c *client.Client, s Schedule) error {
	params := client.Params{}

	if s.Mode != nil {
		params["mode"] = *s.Mode

		if *s.Mode == ModeAlways {
			return c.Call(ctx, MethodSchedulerSet, params, nil)
		}
	}

	if s.Days != nil {
		week := make([]bool, 7)
		for i := range week {
			week[i] = slices.Contains(s.Days, int64(i))
		}

		params["week"] = week
	}

	if s.StartHour != nil {
		params["start"] = map[string]any{"hour": *s.StartHour}
	}

	if s.Duration != nil {
		params["duration"] = *s.Duration
	}

	return c.Call(ctx, MethodSchedulerSet, params, nil)
}

// SetThumbnailQuality writes the thumbnail quality.
func SetThumbnailQuality(ctx context.Context, c *client.Client, quality string) error {
	return c.Call(ctx, MethodThumbnailSet, client.Params{"thumbnail_quality": quality}, nil)
}

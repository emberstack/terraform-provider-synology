package indexing_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// An entry DSM's reply gives in part still reads, but SetFolders does not send
// it back: DSM would store it without its name or types, or as another kind of
// folder.
func TestIncompleteFolder(t *testing.T) {
	t.Parallel()

	const path = "/tfacc-mi/a"

	for name, tc := range map[string]struct {
		entry   map[string]any
		want    indexing.Folder
		refusal string
	}{
		"no types": {
			map[string]any{"path": path, "name": "a", "default": true},
			indexing.Folder{Path: path, Name: "a", Types: []string{}, Default: true, Missing: []string{"types"}}, "lacks types of " + path,
		},
		"bad types": {
			map[string]any{"path": path, "name": "a", "default": false, "types": "photo"},
			indexing.Folder{Path: path, Name: "a", Types: []string{}, Missing: []string{"types"}}, "lacks types of " + path,
		},
		"no name": {
			map[string]any{"path": path, "default": false, "types": []string{"photo"}},
			indexing.Folder{Path: path, Types: []string{"photo"}, Missing: []string{"name"}}, "lacks name of " + path,
		},
		"no default": {
			map[string]any{"path": path, "name": "a", "types": []string{"video", "photo"}},
			indexing.Folder{Path: path, Name: "a", Types: []string{"photo", "video"}, Missing: []string{"default"}}, "lacks default of " + path,
		},
		"only a path": {
			map[string]any{"path": path},
			indexing.Folder{Path: path, Types: []string{}, Missing: []string{"name", "types", "default"}}, "lacks name, types, default of " + path,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			c, _ := dsmtest.FakeClient(t, f)
			ctx := context.Background()

			// The fake stores the entry as it is sent.
			if err := c.Call(ctx, indexing.MethodFolderSet, client.Params{"folders": []map[string]any{tc.entry}}, nil); err != nil {
				t.Fatal(err)
			}

			got, err := indexing.GetFolders(ctx, c)
			if err != nil || len(got) != 1 {
				t.Fatalf("GetFolders = %+v, %v; want the one folder", got, err)
			}

			// Whether the folder exists is no part of a write.
			got[0].Exists = nil
			if !reflect.DeepEqual(got[0], tc.want) {
				t.Errorf("GetFolders = %+v, want %+v", got[0], tc.want)
			}

			err = indexing.SetFolders(ctx, c, got)

			var refused *client.RequestError
			if !errors.As(err, &refused) || !strings.Contains(refused.What, tc.refusal) {
				t.Errorf("SetFolders = %v, want a RequestError that says %q", err, tc.refusal)
			}

			if n := f.Calls("SYNO.Core.MediaIndexing.IndexFolder.set"); n != 1 {
				t.Errorf("%d set calls, want the test's own only", n)
			}
		})
	}
}

// An entry without its path says nothing about any folder.
func TestGetFoldersWithoutPath(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/tfacc-mi/a", "a", false, "photo")
	f.ChangeMediaFolder("/tfacc-mi/a", "path", "")

	c, _ := dsmtest.FakeClient(t, f)

	var unexpected *client.UnexpectedReplyError
	if got, err := indexing.GetFolders(context.Background(), c); !errors.As(err, &unexpected) {
		t.Errorf("GetFolders = %+v, %v; want an UnexpectedReplyError", got, err)
	}
}

// A week with no day on is an empty list; one DSM did not return is nil.
func TestGetScheduleWeek(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	if s, err := indexing.GetSchedule(ctx, c); err != nil || s.Days == nil || len(s.Days) != 0 {
		t.Errorf("a week with no day on = %v, %v; want an empty list", s.Days, err)
	}

	f.ChangeSetting("SYNO.Core.MediaIndexing.Scheduler", "week", nil)

	if s, err := indexing.GetSchedule(ctx, c); err != nil || s.Days != nil {
		t.Errorf("no week = %v, %v; want nil", s.Days, err)
	}
}

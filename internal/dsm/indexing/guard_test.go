package indexing_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// The write guard sees only the paths a whole-list write sends: with a write
// prefix, SetFolders reads the list first and refuses to drop a folder outside the prefixed
// shared folders, while a prefixed one may go.
func TestSetFoldersGuardsDroppedFolders(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/media/old", "old", false, "music")
	f.AddMediaFolder("/tfacc-mi/a", "a", false, "photo")

	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()
	mine := indexing.Folder{Path: "/tfacc-mi/b", Name: "b", Types: []string{indexing.TypePhoto}}

	err := indexing.SetFolders(ctx, c, []indexing.Folder{mine})
	if err == nil || !strings.Contains(err.Error(), `write guard: the write would stop indexing a folder it may not change: path "/media/old"`) {
		t.Fatalf("dropping /media/old = %v, want the write guard's refusal naming its reason", err)
	}

	if n := f.Calls("SYNO.Core.MediaIndexing.IndexFolder.set"); n != 0 {
		t.Fatalf("%d set calls; the refused write must not be sent", n)
	}

	if err := indexing.SetFolders(ctx, c, nil); err == nil {
		t.Fatal("dropping every folder passed the guard")
	}

	if got := f.MediaFolders(); !slices.Equal(got, []string{"/media/old", "/tfacc-mi/a"}) {
		t.Errorf("DSM indexes %v after refused writes", got)
	}
}

// Dropping only folders inside prefixed shared folders passes the guard.
func TestSetFoldersDropsPrefixedFolders(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/tfacc-mi/a", "a", false, "photo")

	c, _ := dsmtest.FakeClient(t, f)
	mine := indexing.Folder{Path: "/tfacc-mi/b", Name: "b", Types: []string{indexing.TypePhoto}}

	if err := indexing.SetFolders(context.Background(), c, []indexing.Folder{mine}); err != nil {
		t.Fatalf("dropping /tfacc-mi/a: %v", err)
	}

	if got := f.MediaFolders(); !slices.Equal(got, []string{"/tfacc-mi/b"}) {
		t.Errorf("DSM indexes %v", got)
	}
}

// A write the guard refuses for itself keeps the guard's reason, and DSM's
// list is not read for it: here settings writes are not allowed at all.
func TestSetFoldersGuardKeepsReason(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/media/old", "old", false, "music")

	c, err := client.New(client.Config{
		Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true,
		ShapeDir: t.TempDir(), WritePrefix: dsmtest.Prefix,
	})
	if err != nil {
		t.Fatal(err)
	}

	mine := indexing.Folder{Path: "/tfacc-mi/b", Name: "b", Types: []string{indexing.TypePhoto}}

	err = indexing.SetFolders(context.Background(), c, []indexing.Folder{mine})
	if err == nil || !strings.Contains(err.Error(), "write guard: settings writes are not allowed on this DSM") {
		t.Fatalf("SetFolders = %v, want the guard's refusal of settings writes", err)
	}

	if n := f.Calls("SYNO.Core.MediaIndexing.IndexFolder.get") + f.Calls("SYNO.Core.MediaIndexing.IndexFolder.set"); n != 0 {
		t.Errorf("%d IndexFolder calls; a write the guard refuses reads and sends nothing", n)
	}
}

// Without a write prefix there is nothing to guard, and the list is not read.
func TestSetFoldersUnguardedReadsNothing(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddMediaFolder("/media/old", "old", false, "music")

	c, err := client.New(client.Config{
		Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true,
		ShapeDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	folders := []indexing.Folder{{Path: "/media/new", Name: "new", Types: []string{indexing.TypePhoto}}}
	if err := indexing.SetFolders(context.Background(), c, folders); err != nil {
		t.Fatalf("SetFolders: %v", err)
	}

	if n := f.Calls("SYNO.Core.MediaIndexing.IndexFolder.get"); n != 0 {
		t.Errorf("%d IndexFolder.get calls, want none", n)
	}

	if n := f.Calls("SYNO.Core.MediaIndexing.IndexFolder.set"); n != 1 {
		t.Errorf("%d IndexFolder.set calls, want 1", n)
	}
}

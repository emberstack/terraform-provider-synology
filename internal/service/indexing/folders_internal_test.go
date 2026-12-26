package indexing

import (
	"reflect"
	"testing"

	dsmindexing "github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
)

func folder(path string, isDefault bool, types ...string) dsmindexing.Folder {
	return dsmindexing.Folder{Path: path, Name: path[1:], Default: isDefault, Types: types}
}

// A default folder shows only where it is listed.
func TestManaged(t *testing.T) {
	t.Parallel()

	photo, music, own := folder("/photo", true, "photo"), folder("/music", true, "music"), folder("/media", false, "video")
	current := []dsmindexing.Folder{photo, music, own}

	if got, want := managed(current, nil), []dsmindexing.Folder{own}; !reflect.DeepEqual(got, want) {
		t.Errorf("managed without a list = %v, want %v", got, want)
	}

	if got, want := managed(current, []dsmindexing.Folder{folder("/photo", false)}), []dsmindexing.Folder{own, photo}; !reflect.DeepEqual(got, want) {
		t.Errorf("managed with /photo listed = %v, want %v", got, want)
	}
}

// The write keeps every default folder a default one: the listed ones as the
// configuration has them, the others as DSM has them. A folder of DSM's that
// is neither goes.
func TestMerge(t *testing.T) {
	t.Parallel()

	current := []dsmindexing.Folder{folder("/photo", true, "photo"), folder("/old", false, "music"), folder("/music", true, "music")}
	want := []dsmindexing.Folder{folder("/media", false, "video"), folder("/photo", false, "photo", "video")}

	got := merge(current, want)
	if list := []dsmindexing.Folder{folder("/photo", true, "photo", "video"), folder("/music", true, "music"), folder("/media", false, "video")}; !reflect.DeepEqual(got, list) {
		t.Errorf("merge = %v, want %v", got, list)
	}

	if !sameFolders(managed(got, want), want) {
		t.Errorf("DSM's list after the write shows %v, want %v", managed(got, want), want)
	}
}

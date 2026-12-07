package universalsearch

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Folder is one indexed folder. Path is always set.
type Folder struct {
	// Path is the folder's NAS path, such as /docs/manuals.
	Path       string
	Name       *string
	Document   *bool
	Audio      *bool
	Video      *bool
	Photo      *bool
	Privileged *bool
	// Owner and Group are who the indexing rule belongs to, as DSM keeps
	// them; an edit sends them back unchanged, as DSM's form does.
	Owner *string
	Group *string
}

// ListFolders returns every indexed folder, sorted by path. The list must be
// complete.
func ListFolders(ctx context.Context, c *client.Client) ([]Folder, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodFolderList, client.Params{"direction": "asc", "sort_by": "path", "offset": 0}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodFolderList, data, "folder")
	if err != nil {
		return nil, err
	}

	folders := make([]Folder, 0, len(items))

	for _, o := range items {
		p := o.String("path")
		if p == nil || *p == "" {
			return nil, &client.UnexpectedReplyError{API: apiFolder, Method: MethodFolderList.Name, What: "a folder lacks its path"}
		}

		folders = append(folders, Folder{
			Path: *p, Name: o.String("name"),
			Document: o.Bool("document"), Audio: o.Bool("audio"), Video: o.Bool("video"), Photo: o.Bool("photo"),
			Privileged: o.Bool("privileged"),
			Owner:      o.String("owner"),
			Group:      o.String("group"),
		})
	}

	slices.SortFunc(folders, func(a, b Folder) int { return strings.Compare(a.Path, b.Path) })

	return folders, nil
}

// FindFolder returns the indexed folder with path, or found=false.
func FindFolder(ctx context.Context, c *client.Client, path string) (Folder, bool, error) {
	folders, err := ListFolders(ctx, c)
	if err != nil {
		return Folder{}, false, err
	}

	i := slices.IndexFunc(folders, func(f Folder) bool { return f.Path == path })
	if i < 0 {
		return Folder{}, false, nil
	}

	return folders[i], true, nil
}

// Settings are the search engine's settings a user may change. A nil field
// is one DSM did not return.
type Settings struct {
	KeywordFilter     *bool
	PreloadIndices    *bool
	ChineseDictionary *bool
	Vmtouch           *bool
	VmtouchReserve    *int64
	VmtouchOption     *bool
}

// GetSettings reads the settings.
func GetSettings(ctx context.Context, c *client.Client) (Settings, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodSettingsGet, client.Params{}, &o); err != nil {
		return Settings{}, err
	}

	return Settings{
		KeywordFilter:     o.Bool("enable_keyword_filter"),
		PreloadIndices:    o.Bool("enable_preload_indices"),
		ChineseDictionary: o.Bool("enable_cppjieba_dict"),
		Vmtouch:           o.Bool("enable_vmtouch"),
		VmtouchReserve:    o.Int("vmtouch_reserve_mem"),
		VmtouchOption:     o.Bool("display_vmtouch_option"),
	}, nil
}

package universalsearch

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// FolderSpec is what Universal Search indexes in a folder.
type FolderSpec struct {
	Path     string
	Name     string
	Document bool
	Audio    bool
	Video    bool
	Photo    bool
}

func (s FolderSpec) param() map[string]any {
	return map[string]any{
		"path": s.Path, "name": s.Name, "document": s.Document, "audio": s.Audio, "video": s.Video, "photo": s.Photo, "privileged": false,
	}
}

// AddFolder indexes a folder. DSM starts indexing it.
func AddFolder(ctx context.Context, c *client.Client, s FolderSpec) error {
	return c.Call(ctx, MethodFolderAdd, client.Params{"folder": []map[string]any{s.param()}}, nil)
}

// SetFolder changes what DSM indexes in the folder s.Path. The rule's
// privileged flag, owner and group are sent back as current, the folder as
// DSM lists it, has them: DSM's form keeps them on an edit.
func SetFolder(ctx context.Context, c *client.Client, s FolderSpec, current Folder) error {
	p := s.param()
	p["privileged"] = current.Privileged != nil && *current.Privileged

	if current.Owner != nil {
		p["owner"] = *current.Owner
	}

	if current.Group != nil {
		p["group"] = *current.Group
	}

	return c.Call(ctx, MethodFolderSet, client.Params{"folder": []map[string]any{p}}, nil)
}

// DeleteFolders stops indexing the folders.
func DeleteFolders(ctx context.Context, c *client.Client, paths ...string) error {
	return c.Call(ctx, MethodFolderDelete, client.Params{"path": paths}, nil)
}

// SetSettings writes the whole settings object: s completed from current.
func SetSettings(ctx context.Context, c *client.Client, s, current Settings) error {
	pick := func(a, b *bool) bool {
		if a != nil {
			return *a
		}

		return b != nil && *b
	}

	reserve := current.VmtouchReserve
	if s.VmtouchReserve != nil {
		reserve = s.VmtouchReserve
	}

	data := map[string]any{
		"enable_keyword_filter":  pick(s.KeywordFilter, current.KeywordFilter),
		"enable_preload_indices": pick(s.PreloadIndices, current.PreloadIndices),
		"enable_cppjieba_dict":   pick(s.ChineseDictionary, current.ChineseDictionary),
		"enable_vmtouch":         pick(s.Vmtouch, current.Vmtouch),
		"display_vmtouch_option": pick(s.VmtouchOption, current.VmtouchOption),
	}

	if reserve != nil {
		data["vmtouch_reserve_mem"] = *reserve
	}

	return c.Call(ctx, MethodSettingsSet, client.Params{"data": data}, nil)
}

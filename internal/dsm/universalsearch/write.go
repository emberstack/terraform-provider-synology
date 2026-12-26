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
// DSM lists it, has them: DSM's form keeps them on an edit. One DSM did not
// list is left out, not sent as false or empty.
func SetFolder(ctx context.Context, c *client.Client, s FolderSpec, current Folder) error {
	p := s.param()

	if current.Privileged != nil {
		p["privileged"] = *current.Privileged
	} else {
		delete(p, "privileged")
	}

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

// SetSettings writes the settings DSM takes as one object: s holds every
// setting GetSettings answered, the changed ones in place. A nil field, one
// DSM did not report, is left out, not sent as off.
func SetSettings(ctx context.Context, c *client.Client, s Settings) error {
	data := map[string]any{}

	for key, on := range map[string]*bool{
		"enable_keyword_filter":  s.KeywordFilter,
		"enable_preload_indices": s.PreloadIndices,
		"enable_cppjieba_dict":   s.ChineseDictionary,
		"enable_vmtouch":         s.Vmtouch,
		"display_vmtouch_option": s.VmtouchOption,
	} {
		if on != nil {
			data[key] = *on
		}
	}

	if s.VmtouchReserve != nil {
		data["vmtouch_reserve_mem"] = *s.VmtouchReserve
	}

	return c.Call(ctx, MethodSettingsSet, client.Params{"data": data}, nil)
}

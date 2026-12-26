package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Universal Search (SYNO.Finder.*) and the Indexing Service
// (SYNO.Core.MediaIndexing.*). Universal Search indexes only folders that
// exist in File Station; it answers 901 to an add of a folder it indexes and
// 502 to a delete of one it does not. The Indexing Service stores any list of
// folders and answers whether each exists. It keeps the schedule's days and
// hours while its mode is always.

type fakeSearchFolder struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Document   bool   `json:"document"`
	Audio      bool   `json:"audio"`
	Video      bool   `json:"video"`
	Photo      bool   `json:"photo"`
	Privileged bool   `json:"privileged"`
	Owner      string `json:"owner"`
	Group      string `json:"group"`
}

type searchState struct {
	folders []*fakeSearchFolder
	media   []map[string]any
}

func init() {
	addSettingsGroup("SYNO.Finder.Settings", map[string]any{
		"db_reading_method": "fs_directory", "display_vmtouch_option": true, "enable_cppjieba_dict": false,
		"enable_keyword_filter": true, "enable_mlock": false, "enable_preload_indices": true, "enable_vmtouch": false,
		"max_alive_db_count": 1024.0, "max_search_hit_count": 100000.0, "reader_alive_timeout": 1800.0,
		"synotifyd_event_mask": 65484.0, "vmtouch_reserve_mem": 30.0,
	}, "enable_keyword_filter", "enable_preload_indices", "enable_cppjieba_dict", "enable_vmtouch", "vmtouch_reserve_mem", "display_vmtouch_option")
	addSettingsGroup("SYNO.Core.MediaIndexing.Scheduler", map[string]any{
		"duration": 1.0, "manual_action_by_user": "none", "mode": "always", "start": map[string]any{"hour": 0.0},
		"week": []any{false, false, false, false, false, false, false},
	}, "mode", "week", "start", "duration")
	addSettingsGroup("SYNO.Core.MediaIndexing.ThumbnailQuality", map[string]any{"packages": []any{}, "thumbnail_quality": "normal"}, "thumbnail_quality")

	register(map[string]API{
		"SYNO.Finder.FileIndexing.Folder":          {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Finder.Settings":                     {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.MediaIndexing.IndexFolder":      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.MediaIndexing.Scheduler":        {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.MediaIndexing.ThumbnailQuality": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api, ok := strings.CutSuffix(key, "."+method)
		if !ok || (!strings.HasPrefix(api, "SYNO.Finder.") && !strings.HasPrefix(api, "SYNO.Core.MediaIndexing.")) {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		switch api {
		case "SYNO.Finder.FileIndexing.Folder":
			f.searchFolder(w, method, form)
		case "SYNO.Finder.Settings":
			f.finderSettings(w, method, form)
		case "SYNO.Core.MediaIndexing.IndexFolder":
			f.mediaFolders(w, method, form)
		default:
			f.serveSettings(w, api, method, form)
		}

		return true
	})
}

// search returns the indexing state. Callers hold f.mu.
func (f *Fake) search() *searchState {
	return familyState(f, "search", func() *searchState { return &searchState{media: []map[string]any{}} })
}

func (f *Fake) searchFolder(w http.ResponseWriter, method string, form url.Values) {
	s := f.search()

	switch method {
	case "list":
		items := make([]*fakeSearchFolder, 0, len(s.folders))
		items = append(items, s.folders...)
		replyOK(w, map[string]any{"folder": items, "offset": 0, "total": len(items)})
	case "add", "set":
		folders, ok := jsonValue[[]fakeSearchFolder](form, "folder")
		if !ok || len(folders) == 0 {
			replyFail(w, 120)
			return
		}

		for _, folder := range folders {
			if n, exists := f.node(folder.Path); !exists || !n.dir {
				replyFail(w, 120)
				return
			}

			i := slices.IndexFunc(s.folders, func(x *fakeSearchFolder) bool { return x.Path == folder.Path })

			switch {
			case method == "add" && i >= 0:
				replyFail(w, 901)
				return
			case method == "add":
				// DSM records who added the folder.
				if folder.Owner == "" {
					folder.Owner = f.Username
				}

				s.folders = append(s.folders, &folder)
			case i < 0:
				replyFail(w, 120)
				return
			default:
				s.folders[i] = &folder
			}
		}

		replyOK(w, nil)
	case "delete":
		paths, ok := jsonValue[[]string](form, "path")
		if !ok {
			replyFail(w, 120)
			return
		}

		for _, p := range paths {
			if !slices.ContainsFunc(s.folders, func(x *fakeSearchFolder) bool { return x.Path == p }) {
				replyFail(w, 502)
				return
			}
		}

		s.folders = slices.DeleteFunc(s.folders, func(x *fakeSearchFolder) bool { return slices.Contains(paths, x.Path) })
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// finderSettings takes the settings as one data object.
func (f *Fake) finderSettings(w http.ResponseWriter, method string, form url.Values) {
	if method != "set" {
		f.serveSettings(w, "SYNO.Finder.Settings", method, form)
		return
	}

	data, ok := jsonValue[map[string]any](form, "data")
	if !ok {
		replyFail(w, 120)
		return
	}

	flat := url.Values{}

	for k, v := range data {
		raw, _ := json.Marshal(v)
		flat.Set(k, string(raw))
	}

	if f.settingsWrite(w, f.settingsGroupOf("SYNO.Finder.Settings"), flat) {
		replyOK(w, nil)
	}
}

func (f *Fake) mediaFolders(w http.ResponseWriter, method string, form url.Values) {
	s := f.search()

	switch method {
	case "get":
		items := make([]map[string]any, 0, len(s.media))

		for _, m := range s.media {
			item := cloneJSON(m)
			_, exists := f.node(m["path"].(string))
			item["exist"] = exists
			items = append(items, item)
		}

		replyOK(w, map[string]any{"folders": items})
	case "set":
		folders, ok := jsonValue[[]map[string]any](form, "folders")
		if !ok {
			replyFail(w, 120)
			return
		}

		for _, m := range folders {
			if p, ok := m["path"].(string); !ok || p == "" {
				replyFail(w, 120)
				return
			}
		}

		s.media = folders
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// AddMediaFolder adds an indexed media folder, as one added in DSM.
func (f *Fake) AddMediaFolder(path, name string, isDefault bool, types ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	t := make([]any, 0, len(types))
	for _, typ := range types {
		t = append(t, typ)
	}

	s := f.search()
	s.media = append(s.media, map[string]any{"path": path, "name": name, "default": isDefault, "types": t})
}

// ChangeMediaFolder changes one field of the indexed media folder with path; a
// nil v leaves the field out of DSM's replies.
func (f *Fake) ChangeMediaFolder(path, key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, m := range f.search().media {
		if m["path"] != path {
			continue
		}

		if v == nil {
			delete(m, key)
		} else {
			m[key] = cloneJSON(v)
		}

		return
	}

	f.t.Errorf("dsmfake: %s is not an indexed media folder", path)
}

// MediaFolders returns the paths of the indexed media folders.
func (f *Fake) MediaFolders() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := []string{}
	for _, m := range f.search().media {
		out = append(out, m["path"].(string))
	}

	return out
}

// SearchFolder returns the Universal Search folder with path, and whether
// there is one.
func (f *Fake) SearchFolder(path string) (map[string]any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, x := range f.search().folders {
		if x.Path == path {
			return cloneJSON(map[string]any{
				"name": x.Name, "document": x.Document, "audio": x.Audio, "video": x.Video, "photo": x.Photo,
				"privileged": x.Privileged, "owner": x.Owner, "group": x.Group,
			}), true
		}
	}

	return nil, false
}

// SetSearchFolderRule sets who the Universal Search folder with path belongs
// to and whether it is privileged, as DSM keeps them for a folder another
// administrator indexed.
func (f *Fake) SetSearchFolderRule(path, owner, group string, privileged bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, x := range f.search().folders {
		if x.Path == path {
			x.Owner, x.Group, x.Privileged = owner, group, privileged
		}
	}
}

// AddSearchFolder indexes a folder in Universal Search, as DSM would.
func (f *Fake) AddSearchFolder(path, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.search()
	s.folders = append(s.folders, &fakeSearchFolder{Path: path, Name: name, Document: true})
}

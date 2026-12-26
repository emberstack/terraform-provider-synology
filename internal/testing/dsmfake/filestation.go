package dsmfake

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
)

// File Station. A path's first segment is a shared folder from Shares; files
// and folders below it live in memory. Removing a shared folder from Shares
// (RemoveShare) makes them unreachable, as an unmounted volume does; deleting
// it through the API deletes them.

// Codes DSM answers File Station with.
const (
	codeFileNotFound     = 408
	codeFileExists       = 414
	codeFileDeleteFailed = 900
	codeFileCreateFailed = 1100
	codeUploadParameter  = 401
)

func init() {
	// File Station's APIs are in DefaultAPIs and its form methods in serve;
	// this routes its uploads.
	registerUpload(nil, func(*Fake, http.ResponseWriter, string, string, url.Values) bool { return false },
		func(f *Fake, w http.ResponseWriter, key string, up *Upload) bool {
			if key != "SYNO.FileStation.Upload.upload" {
				return false
			}

			f.fileStationUpload(w, up)

			return true
		})
}

type fsNode struct {
	dir  bool
	data []byte
	// crtime is the node's creation time in Unix seconds; a rename or move
	// keeps it, as DSM does.
	crtime int64
}

func fileStationAPIs() map[string]API {
	return map[string]API{
		"SYNO.FileStation.List":         {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.FileStation.CreateFolder": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.FileStation.Upload":       {Path: "entry.cgi", MinVersion: 2, MaxVersion: 3, RequestFormat: "JSON"},
		"SYNO.FileStation.Download":     {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.FileStation.Delete":       {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	}
}

// shareRoot reports whether p is the root of a shared folder in Shares.
// Callers hold f.mu.
func (f *Fake) shareRoot(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.Count(p, "/") != 1 {
		return false
	}

	for _, s := range f.Shares {
		if s["name"] == p[1:] {
			return true
		}
	}

	return false
}

// node returns what lies at p: a shared folder's root, or a node below an
// existing shared folder. Callers hold f.mu.
func (f *Fake) node(p string) (*fsNode, bool) {
	if f.shareRoot(p) {
		return &fsNode{dir: true}, true
	}

	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(segments) < 2 || !f.shareRoot("/"+segments[0]) {
		return nil, false
	}

	if n, ok := f.inMount(p); ok {
		return n, true
	}

	n, ok := f.fs[p]

	return n, ok
}

// children returns what folder holds: for a mount point, what the mounted
// image holds at its top. Callers hold f.mu.
func (f *Fake) children(folder string) []string {
	if f.mountedAt(folder) {
		return f.mountedChildren(folder)
	}

	var out []string
	for p := range f.fs {
		if path.Dir(p) == folder {
			if _, ok := f.node(p); ok {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)

	return out
}

// mkdirAll creates every missing folder up to p inside an existing shared
// folder. Callers hold f.mu.
func (f *Fake) mkdirAll(p string) bool {
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if !f.shareRoot("/" + segments[0]) {
		return false
	}

	current := "/" + segments[0]
	for _, s := range segments[1:] {
		current += "/" + s
		if n, ok := f.fs[current]; ok {
			if !n.dir {
				return false
			}

			continue
		}

		f.fs[current] = &fsNode{dir: true, crtime: f.fsNow()}
	}

	return true
}

// entry is one file or folder as getinfo and list return it: the additional
// fields only when asked for, as DSM does.
func (f *Fake) entry(p string, n *fsNode, additional []string) map[string]any {
	e := map[string]any{"path": p, "name": path.Base(p), "isdir": n.dir}

	values := map[string]any{
		"real_path": f.volumeOf(p) + p,
		"size":      len(n.data),
		"owner":     map[string]any{"user": f.Username, "group": "users", "uid": 1026, "gid": 100},
		"time":      f.entryTimes(p, n),
		"perm": map[string]any{
			"posix": 777, "is_acl_mode": true,
			"acl": map[string]any{"append": true, "del": true, "exec": true, "read": true, "write": true},
		},
		"mount_point_type": f.mountPointType(p),
	}
	extra := map[string]any{}

	for _, key := range additional {
		if v, ok := values[key]; ok {
			extra[key] = v
		}
	}

	if len(extra) > 0 {
		e["additional"] = extra
	}

	return e
}

// volumeOf returns the volume of the shared folder p lies in. Callers hold
// f.mu.
func (f *Fake) volumeOf(p string) string {
	name := strings.SplitN(strings.TrimPrefix(p, "/"), "/", 2)[0]
	for _, s := range f.Shares {
		if s["name"] == name {
			if v, ok := s["vol_path"].(string); ok {
				return v
			}
		}
	}

	return ""
}

func jsonValue[T any](form map[string][]string, key string) (T, bool) {
	var v T
	raw := ""
	if values := form[key]; len(values) > 0 {
		raw = values[0]
	}

	return v, raw != "" && json.Unmarshal([]byte(raw), &v) == nil
}

// fileStation serves File Station's form-encoded methods. Callers hold f.mu.
func (f *Fake) fileStation(w http.ResponseWriter, key string, form map[string][]string) {
	switch key {
	case "SYNO.FileStation.List.getinfo":
		paths, ok := jsonValue[[]string](form, "path")
		if !ok || len(paths) == 0 {
			replyFail(w, 400)
			return
		}

		additional, _ := jsonValue[[]string](form, "additional")

		files := make([]map[string]any, 0, len(paths))
		for _, p := range paths {
			if n, found := f.node(p); found {
				files = append(files, f.entry(p, n, additional))
			} else {
				files = append(files, map[string]any{"code": codeFileNotFound, "path": p})
			}
		}

		replyOK(w, map[string]any{"files": files})
	case "SYNO.FileStation.List.list":
		folder, ok := jsonValue[string](form, "folder_path")
		if !ok {
			replyFail(w, 400)
			return
		}

		n, found := f.node(folder)
		if !found || !n.dir {
			replyFail(w, codeFileNotFound)
			return
		}

		all := f.children(folder)
		additional, _ := jsonValue[[]string](form, "additional")
		offset, _ := jsonValue[int](form, "offset")
		limit, hasLimit := jsonValue[int](form, "limit")

		files := []map[string]any{}
		for i, p := range all {
			if i < offset || (hasLimit && limit >= 0 && len(files) >= limit) {
				continue
			}

			child, _ := f.node(p)
			files = append(files, f.entry(p, child, additional))
		}

		replyOK(w, map[string]any{"files": files, "total": len(all), "offset": offset})
	case "SYNO.FileStation.CreateFolder.create":
		parents, ok1 := jsonValue[[]string](form, "folder_path")
		names, ok2 := jsonValue[[]string](form, "name")
		force, _ := jsonValue[bool](form, "force_parent")
		if !ok1 || !ok2 || len(parents) != len(names) || len(names) == 0 {
			replyFail(w, 400)
			return
		}

		folders := []map[string]any{}
		for i, parent := range parents {
			target := parent + "/" + names[i]

			// With force_parent, DSM answers an existing folder with
			// success.
			if n, exists := f.node(target); exists {
				if force && n.dir {
					folders = append(folders, map[string]any{"isdir": true, "name": names[i], "path": target})
					continue
				}

				replyFailPaths(w, codeFileCreateFailed, codeFileExists, target)
				return
			}

			if n, ok := f.node(parent); !ok || !n.dir {
				if !force || !f.mkdirAll(parent) {
					replyFailPaths(w, codeFileCreateFailed, codeFileNotFound, target)
					return
				}
			}

			f.fs[target] = &fsNode{dir: true, crtime: f.fsNow()}
			folders = append(folders, map[string]any{"isdir": true, "name": names[i], "path": target})
		}

		replyOK(w, map[string]any{"folders": folders})
	case "SYNO.FileStation.Download.download":
		paths, ok := jsonValue[[]string](form, "path")
		if !ok || len(paths) != 1 {
			replyFail(w, 400)
			return
		}

		n, found := f.node(paths[0])
		if !found {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<html>404 Not Found</html>")

			return
		}

		data := n.data
		if n.dir {
			data = []byte("PK\x03\x04 an archive of the folder")
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(paths[0])}))
		_, _ = w.Write(data)
	case "SYNO.FileStation.Delete.delete":
		paths, ok := jsonValue[[]string](form, "path")
		recursive, hasRecursive := jsonValue[bool](form, "recursive")
		if !hasRecursive {
			f.t.Errorf("dsmfake: SYNO.FileStation.Delete.delete without recursive; DSM deletes recursively unless told not to")
			recursive = true
		}

		if !ok || len(paths) == 0 {
			replyFail(w, 400)
			return
		}

		for _, p := range paths {
			n, found := f.node(p)
			if !found || f.shareRoot(p) {
				// DSM reports success for a missing path.
				continue
			}

			if n.dir && len(f.children(p)) > 0 {
				if !recursive {
					replyFailPaths(w, codeFileDeleteFailed, codeFileDeleteFailed, p)
					return
				}

				for q := range f.fs {
					if strings.HasPrefix(q, p+"/") {
						delete(f.fs, q)
					}
				}
			}

			delete(f.fs, p)
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

func replyFailPaths(w http.ResponseWriter, code, inner int, p string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{
		"code": code, "errors": []map[string]any{{"code": inner, "path": p}},
	}})
}

// fileStationUpload answers SYNO.FileStation.Upload's multipart POST. Strict
// like DSM and more: one file part, named file and last; the session in the
// id cookie (DSM answers 119 otherwise); and plain-text values (DSM answers
// 401 to a JSON-quoted path).
func (f *Fake) fileStationUpload(w http.ResponseWriter, up *Upload) {
	if !up.CookieSession {
		replyFail(w, 119)
		return
	}

	if len(up.Files) != 1 || up.Files[0].Field != "file" {
		f.t.Errorf("dsmfake: File Station upload with file parts %v; it takes one, named file", up.fileFields())
		replyFail(w, 400)
		return
	}

	if up.Order[len(up.Order)-1] != "file" {
		f.t.Errorf("dsmfake: File Station upload with parts %v; the file must come last", up.Order)
	}

	in := f.takeInjected("SYNO.FileStation.Upload.upload", up.sid)

	applyInjected(w, in, uploadReply(up.Files[0].Name, false), func(w http.ResponseWriter) {
		f.answerRecorded(w, "SYNO.FileStation.Upload", "upload", up.Fields.Get("version"), func(w http.ResponseWriter) { f.storeUpload(w, up) })
	})
}

// uploadReply is the data DSM answers an upload with.
func uploadReply(filename string, skipped bool) map[string]any {
	return map[string]any{"blSkip": skipped, "file": filename, "pid": 1, "progress": 1}
}

// storeUpload stores up's file and answers as DSM does.
func (f *Fake) storeUpload(w http.ResponseWriter, up *Upload) {
	fields := up.Fields
	filename, content := up.Files[0].Name, up.Files[0].Content

	dest := fields.Get("path")
	if strings.HasPrefix(dest, `"`) {
		replyFail(w, codeUploadParameter)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if n, ok := f.node(dest); !ok || !n.dir {
		if fields.Get("create_parents") != "true" || !f.mkdirAll(dest) {
			replyFail(w, codeFileNotFound)
			return
		}
	}

	target := dest + "/" + filename
	if n, exists := f.node(target); exists {
		switch {
		case n.dir:
			replyFail(w, codeFileExists)
			return
		case fields.Get("overwrite") == "false":
			replyOK(w, uploadReply(filename, true))
			return
		case fields.Get("overwrite") != "true":
			replyFail(w, codeFileExists)
			return
		}
	}

	// DSM replaces an overwritten file: it gets a new crtime.
	f.fs[target] = &fsNode{data: append([]byte(nil), content...), crtime: f.fsNow()}
	replyOK(w, uploadReply(filename, false))
}

// AddFile puts a file at p, creating missing folders, as an edit outside
// Terraform would.
func (f *Fake) AddFile(p string, content []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !f.mkdirAll(path.Dir(p)) {
		f.t.Fatalf("dsmfake: cannot write %s: its shared folder is missing", p)
	}

	f.fs[p] = &fsNode{data: append([]byte(nil), content...), crtime: f.fsNow()}
}

// EditFile writes content into the existing file p in place, as an edit
// over SMB or in DSM's text editor does: unlike an upload, which replaces the
// file, it keeps the file's creation time.
func (f *Fake) EditFile(p string, content []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n, ok := f.fs[p]
	if !ok || n.dir {
		f.t.Fatalf("dsmfake: no file to edit at %s", p)
	}

	n.data = append([]byte(nil), content...)
}

// AddFolder creates the folder p and any missing parents.
func (f *Fake) AddFolder(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !f.mkdirAll(p) {
		f.t.Fatalf("dsmfake: cannot create %s: its shared folder is missing", p)
	}
}

// RemovePath deletes p and everything below it.
func (f *Fake) RemovePath(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for q := range f.fs {
		if q == p || strings.HasPrefix(q, p+"/") {
			delete(f.fs, q)
		}
	}
}

// FileContent returns the content of the file at p.
func (f *Fake) FileContent(p string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n, ok := f.node(p)
	if !ok || n.dir {
		return nil, false
	}

	return append([]byte(nil), n.data...), true
}

// IsFolder reports whether a folder exists at p.
func (f *Fake) IsFolder(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	n, ok := f.node(p)

	return ok && n.dir
}

// PathExists reports whether anything exists at p.
func (f *Fake) PathExists(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	_, ok := f.node(p)

	return ok
}

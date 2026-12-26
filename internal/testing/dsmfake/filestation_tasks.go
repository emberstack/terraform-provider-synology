package dsmfake

import (
	"crypto/md5" //nolint:gosec // DSM's MD5 task, reproduced; not a security check
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
)

// File Station's background tasks (MD5, DirSize, CopyMove, Delete.start),
// Rename and the sharing links and ISO mounts in filestation_sharing.go and
// filestation_mount.go. Tasks do their work when they start and report it
// through status: TaskPolls times unfinished, then finished once, after which
// DSM drops the task and answers 599, as it does.

const (
	codeNoSuchTask          = 599
	codeNoFile              = 418
	codeMoveFailed          = 1001
	codeMoveNoDest          = 1002
	codeMoveConflict        = 1003
	codeRenameFailed        = 1200
	codeReadOnly            = 411
	codeSharingNoSuch       = 401
	codeNoPrivilege         = 407
	codeMountPoint          = 421
	fsClockStart      int64 = 1_796_000_000
)

type fsTask struct {
	polls int
	data  map[string]any
}

// fsExtra is the state the File Station extensions keep in the fake.
type fsExtra struct {
	clock     int64
	nextTask  int
	taskPolls int
	tasks     map[string]*fsTask
	links     []map[string]any
	passwords map[string]string
	nextLink  int
	mounts    map[string]*fsMount
	isoOff    bool
	// mountFails holds folders where the next mount_iso is accepted but
	// leaves the mount failed (see MountFailsOnce).
	mountFails map[string]bool
	// after holds functions to run once after the next request to a key.
	after map[string]func()
}

func init() {
	register(map[string]API{
		"SYNO.FileStation.MD5":             {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.FileStation.DirSize":         {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.FileStation.CheckPermission": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"},
		"SYNO.FileStation.Rename":          {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.FileStation.CopyMove":        {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"},
		"SYNO.FileStation.Sharing":         {Path: "entry.cgi", MinVersion: 1, MaxVersion: 3, RequestFormat: "JSON"},
		"SYNO.FileStation.Mount":           {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.FileStation.Mount.List":      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, _ string, form url.Values) bool {
		if !strings.HasPrefix(key, "SYNO.FileStation.") {
			return false
		}

		f.mu.Lock()
		after := f.fsx().after[key]
		delete(f.fsx().after, key)

		defer func() {
			if after != nil {
				after()
			}
		}()

		defer f.mu.Unlock()

		switch key {
		case "SYNO.FileStation.MD5.start":
			f.md5Start(w, form)
		case "SYNO.FileStation.DirSize.start":
			f.dirSizeStart(w, form)
		case "SYNO.FileStation.MD5.status", "SYNO.FileStation.DirSize.status", "SYNO.FileStation.CopyMove.status", "SYNO.FileStation.Delete.status":
			f.taskStatus(w, form)
		case "SYNO.FileStation.CheckPermission.write":
			// A pre-check: nothing is written. DSM answers success for a
			// folder that does not exist, and 411 inside a mounted image.
			folder, _ := jsonValue[string](form, "path")
			if f.mountedAt(folder) {
				replyFail(w, codeReadOnly)
				return true
			}

			replyOK(w, map[string]any{"blSkip": false})
		case "SYNO.FileStation.Rename.rename":
			f.rename(w, form)
		case "SYNO.FileStation.CopyMove.start":
			f.moveStart(w, form)
		case "SYNO.FileStation.Delete.start":
			f.deleteStart(w, form)
		case "SYNO.FileStation.Sharing.list", "SYNO.FileStation.Sharing.create", "SYNO.FileStation.Sharing.edit", "SYNO.FileStation.Sharing.delete":
			f.sharing(w, key, form)
		case "SYNO.FileStation.Mount.mount_iso", "SYNO.FileStation.Mount.unmount", "SYNO.FileStation.Mount.List.get":
			f.mount(w, key, form)
		default:
			return false
		}

		return true
	})
}

// fsx returns the extensions' state. Callers hold f.mu.
func (f *Fake) fsx() *fsExtra {
	return familyState(f, "filestation", func() *fsExtra {
		return &fsExtra{clock: fsClockStart, tasks: map[string]*fsTask{}, passwords: map[string]string{}, mounts: map[string]*fsMount{}}
	})
}

// fsNow returns a creation time for a new node: one second later than the
// last, so every node's crtime differs. Callers hold f.mu.
func (f *Fake) fsNow() int64 {
	x := f.fsx()
	x.clock++

	return x.clock
}

// AfterOnce runs fn once, right after the fake answers the next request to
// apiMethod (one of the File Station methods this file serves), as a change
// made in DSM between two of the provider's calls.
func (f *Fake) AfterOnce(apiMethod string, fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	x := f.fsx()
	if x.after == nil {
		x.after = map[string]func(){}
	}

	x.after[apiMethod] = fn
}

// SetTaskPolls makes every task started from now on report itself unfinished
// n times before it reports finished.
func (f *Fake) SetTaskPolls(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fsx().taskPolls = n
}

// FailTasks makes every task still kept end as failed, in the form DSM reports
// a move that fails part way. DSM was never recorded failing a delete: a test
// that uses this for one asserts what the provider makes of a failed task, not
// what DSM answers.
func (f *Fake) FailTasks() {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, task := range f.fsx().tasks {
		task.data["status"] = "FAIL"
		task.data["errors"] = []map[string]any{{"code": codeMoveConflict, "path": ""}}
	}
}

// Crtime returns the creation time of the node at p, or 0.
func (f *Fake) Crtime(p string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	if n, ok := f.fs[p]; ok {
		return n.crtime
	}

	return 0
}

// startTask registers a task whose finished status is data and answers its
// taskid. Callers hold f.mu.
func (f *Fake) startTask(w http.ResponseWriter, prefix string, data map[string]any) {
	x := f.fsx()
	x.nextTask++
	id := prefix + strconv.Itoa(x.nextTask)
	data["finished"] = true
	x.tasks[id] = &fsTask{polls: x.taskPolls, data: data}

	replyOK(w, map[string]any{"taskid": id})
}

func (f *Fake) taskStatus(w http.ResponseWriter, form url.Values) {
	id, ok := jsonValue[string](form, "taskid")
	task := f.fsx().tasks[id]

	if !ok || task == nil {
		replyFail(w, codeNoSuchTask)
		return
	}

	if task.polls > 0 {
		task.polls--
		replyOK(w, map[string]any{"finished": false})

		return
	}

	delete(f.fsx().tasks, id)
	replyOK(w, task.data)
}

func (f *Fake) md5Start(w http.ResponseWriter, form url.Values) {
	p, ok := jsonValue[string](form, "file_path")
	n, found := f.node(p)

	if !ok || !found || n.dir {
		replyFail(w, codeNoFile)
		return
	}

	sum := md5.Sum(n.data) //nolint:gosec // see the import
	f.startTask(w, "md5-", map[string]any{"md5": hex.EncodeToString(sum[:])})
}

// inShare reports whether p lies in a shared folder DSM has. Callers hold f.mu.
func (f *Fake) inShare(p string) bool {
	return f.shareRoot("/" + strings.SplitN(strings.TrimPrefix(p, "/"), "/", 2)[0])
}

// dirSizeStart starts a task that counts what lies below a folder. DSM counts
// a file as itself, and a path its shared folder does not have as nothing.
func (f *Fake) dirSizeStart(w http.ResponseWriter, form url.Values) {
	p, ok := jsonValue[string](form, "path")
	if !ok {
		replyFail(w, 400)
		return
	}

	if !f.inShare(p) {
		// DSM starts this task too, and reports the error in its status.
		f.startTask(w, "dirsize-", map[string]any{"errors": []map[string]any{{"code": codeFileNotFound, "path": p}}})
		return
	}

	var size, files, dirs int

	if n, found := f.node(p); found && !n.dir {
		size, files = len(n.data), 1
	}

	for q, child := range f.fs {
		if !strings.HasPrefix(q, p+"/") {
			continue
		}

		if child.dir {
			dirs++
		} else {
			files++
			size += len(child.data)
		}
	}

	f.startTask(w, "dirsize-", map[string]any{"num_dir": dirs, "num_file": files, "total_size": size})
}

// moveTree moves p and everything below it to target, keeping each node's
// crtime. Callers hold f.mu.
func (f *Fake) moveTree(p, target string) {
	for q, n := range f.fs {
		if q == p || strings.HasPrefix(q, p+"/") {
			delete(f.fs, q)
			f.fs[target+strings.TrimPrefix(q, p)] = n
		}
	}
}

func (f *Fake) rename(w http.ResponseWriter, form url.Values) {
	paths, ok1 := jsonValue[[]string](form, "path")
	names, ok2 := jsonValue[[]string](form, "name")

	if !ok1 || !ok2 || len(paths) != 1 || len(names) != 1 {
		replyFail(w, 400)
		return
	}

	p := paths[0]
	target := path.Dir(p) + "/" + names[0]

	if _, found := f.node(p); !found || f.shareRoot(p) {
		replyFailPaths(w, codeRenameFailed, codeFileNotFound, p)
		return
	}

	if _, exists := f.node(target); exists {
		replyFailPaths(w, codeRenameFailed, codeFileExists, target)
		return
	}

	n := f.fs[p]
	f.moveTree(p, target)
	replyOK(w, map[string]any{"files": []map[string]any{{"isdir": n.dir, "name": names[0], "path": target}}})
}

func (f *Fake) moveStart(w http.ResponseWriter, form url.Values) {
	paths, ok1 := jsonValue[[]string](form, "path")
	dest, ok2 := jsonValue[string](form, "dest_folder_path")
	remove, _ := jsonValue[bool](form, "remove_src")

	if _, sent := form["overwrite"]; sent {
		f.neverSent("CopyMove.start with overwrite; with false DSM skips a conflict silently, so the provider never sends it")
	}

	if !ok1 || !ok2 || len(paths) != 1 || !remove {
		replyFail(w, 400)
		return
	}

	p := paths[0]

	if d, found := f.node(dest); !found || !d.dir {
		replyFailPaths(w, codeMoveNoDest, codeFileNotFound, dest)
		return
	}

	target := dest + "/" + path.Base(p)
	if _, exists := f.node(target); exists {
		replyFailPaths(w, codeMoveFailed, codeMoveConflict, p)
		return
	}

	status := map[string]any{
		"dest_folder_path": dest, "path": "", "processed_num": 0, "processing_path": "", "progress": 1,
		"skipstatus": map[string]any{"status": "none"}, "status": "PROCESSING", "total": 0, "transfer_rate": "N/A",
	}

	switch _, found := f.node(p); {
	case dest == p || strings.HasPrefix(dest, p+"/"):
		status["status"] = "FAIL"
		status["errors"] = []map[string]any{{"code": codeMoveConflict, "path": p}}
		delete(status, "skipstatus")
	case found:
		f.moveTree(p, target)
	}

	f.startTask(w, "FileStation_move", status)
}

func (f *Fake) deleteStart(w http.ResponseWriter, form url.Values) {
	paths, ok := jsonValue[[]string](form, "path")
	recursive, _ := jsonValue[bool](form, "recursive")

	if !ok || len(paths) != 1 {
		replyFail(w, 400)
		return
	}

	if !recursive {
		f.neverSent("Delete.start without recursive=true; the provider uses it only for recursive deletes")
	}

	p := paths[0]

	n, found := f.node(p)
	if !found || f.shareRoot(p) {
		f.startTask(w, "FileStation_delete", map[string]any{"path": "", "processed_num": 0, "processing_path": "", "progress": 1, "total": -1})
		return
	}

	if code := f.deleteAroundMounts(p); code != 0 {
		f.startTask(w, "FileStation_delete", map[string]any{
			"errors": []map[string]any{{"code": code, "path": p}}, "found_dir_num": 0, "found_file_num": 0, "found_file_size": 0,
			"has_dir": n.dir, "path": p, "processed_num": 0, "processing_path": p, "progress": 1, "total": 1,
		})

		return
	}

	share := strings.SplitN(strings.TrimPrefix(p, "/"), "/", 2)[0]
	if f.recycleBinOn(share) {
		bin := "/" + share + "/#recycle"
		f.mkdirAll(path.Dir(bin + strings.TrimPrefix(p, "/"+share)))
		f.moveTree(p, bin+strings.TrimPrefix(p, "/"+share))
	} else {
		f.removeTree(p)
	}

	f.startTask(w, "FileStation_delete", map[string]any{
		"found_dir_num": 0, "found_file_num": 0, "found_file_size": 0, "has_dir": n.dir,
		"path": p, "processed_num": 1, "processing_path": p, "progress": 1, "total": 1,
	})
}

// deleteAroundMounts returns the code DSM ends a recursive delete of p with
// when an ISO image is mounted there, or 0. The mount stays; DSM has deleted
// everything else below p by then, also with the recycle bin on. Callers hold
// f.mu.
func (f *Fake) deleteAroundMounts(p string) int {
	if f.mountedAt(p) {
		return codeMountPoint
	}

	var points []string

	for m := range f.fsx().mounts {
		if strings.HasPrefix(m, p+"/") && f.mountedAt(m) {
			points = append(points, m)
		}
	}

	if len(points) == 0 {
		return 0
	}

	for q := range f.fs {
		if strings.HasPrefix(q, p+"/") && !slices.ContainsFunc(points, func(m string) bool { return m == q || strings.HasPrefix(m, q+"/") }) {
			delete(f.fs, q)
		}
	}

	return codeFileDeleteFailed
}

// recycleBinOn reports whether the shared folder name has its recycle bin on.
// Callers hold f.mu.
func (f *Fake) recycleBinOn(name string) bool {
	for _, s := range f.Shares {
		if s["name"] == name {
			on, _ := s["enable_recycle_bin"].(bool)
			return on
		}
	}

	return false
}

// removeTree deletes p and everything below it. Callers hold f.mu.
func (f *Fake) removeTree(p string) {
	for q := range f.fs {
		if q == p || strings.HasPrefix(q, p+"/") {
			delete(f.fs, q)
		}
	}
}

func replyFailIDs(w http.ResponseWriter, code int, id string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{
		"code": code, "errors": []map[string]any{{"id": id}},
	}})
}

// MovePath renames or moves p and everything below it to target, keeping
// each creation time, as a rename or move made in DSM would.
func (f *Fake) MovePath(p, target string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.fs[p]; !ok {
		f.t.Fatalf("dsmfake: nothing to move at %s", p)
	}

	f.moveTree(p, target)
}

// SetCrtime sets the creation time of the node at p, as for two nodes DSM
// created in the same second.
func (f *Fake) SetCrtime(p string, crtime int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n, ok := f.fs[p]
	if !ok {
		f.t.Fatalf("dsmfake: nothing at %s", p)
	}

	n.crtime = crtime
}

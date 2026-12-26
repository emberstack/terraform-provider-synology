package dsmfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// The APIs around shared folders: their snapshots, emptying a recycle bin, and
// permission reports. The volumes they live on are the storage fake's.

func init() {
	register(map[string]API{
		"SYNO.Core.Share.Snapshot":         {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.RecycleBin":             {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Share.PermissionReport": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch key {
		case "SYNO.Core.Share.Snapshot.list", "SYNO.Core.Share.Snapshot.get_share_conf":
		case "SYNO.Core.RecycleBin.start", "SYNO.Core.RecycleBin.get":
		case "SYNO.Core.Share.PermissionReport.export", "SYNO.Core.Share.PermissionReport.export_status",
			"SYNO.Core.Share.PermissionReport.export_stop":
		default:
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		switch {
		case strings.HasPrefix(key, "SYNO.Core.Share.Snapshot."):
			f.snapshot(w, method, form)
		case strings.HasPrefix(key, "SYNO.Core.RecycleBin."):
			f.recycleBin(w, method, form)
		default:
			f.permissionReport(w, method, form)
		}

		return true
	})
}

// extrasState is what the fake keeps for these APIs.
type extrasState struct {
	snapshots map[string][]map[string]any
	// cleaning counts get reads that still answer is_cleaning after a start.
	cleaning     int
	cleanReads   int
	recycleStart []string
	reports      map[string]*reportTask
	nextTask     int
	// nextStatus, when set, answers the next status read of any report
	// task, without finish.
	nextStatus string
	// statusless counts the next status reads that answer neither finish
	// nor a status.
	statusless int
	// unsuccessful, when set, answers the next status read of any report
	// task with finish but without success or a status.
	unsuccessful bool
}

type reportTask struct {
	folders  []string
	savePath string
	file     string
	stopped  bool
}

func newExtrasState() *extrasState {
	return &extrasState{
		snapshots: map[string][]map[string]any{},
		reports:   map[string]*reportTask{},
	}
}

// volume returns the fake volume at p as Volume list reports it, or nil.
// Callers hold f.mu.
func (f *Fake) volume(p string) map[string]any {
	for _, v := range f.storageInfo().volumes {
		if v.path == p {
			return volumeItem(v)
		}
	}

	return nil
}

// SetVolume adds a volume, or overrides the fields Volume list reports for the
// one at the same path, such as an ext4 volume or a read-only one. Its fields
// are DSM's: volume_path, fs_type, volume_attribute, volume_quota_status,
// status, readonly, crashed, size_total_byte.
func (f *Fake) SetVolume(v map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	p, _ := v["volume_path"].(string)
	fsType, _ := v["fs_type"].(string)

	for _, have := range s.volumes {
		if have.path == p {
			if fsType != "" {
				have.fsType = fsType
			}

			have.attrs = maps.Clone(v)

			return
		}
	}

	id := len(s.volumes) + 1
	s.volumes = append(s.volumes, &fakeVolume{
		path: p, fsType: fsType, id: id, size: 1 << 40, free: 1 << 39, space: "/dev/vg" + strconv.Itoa(id), attrs: maps.Clone(v),
	})
}

// shareNamed returns the shared folder named name, or nil. Callers hold f.mu.
func (f *Fake) shareNamed(name string) map[string]any {
	for _, sh := range f.Shares {
		if sh["name"] == name {
			return sh
		}
	}

	return nil
}

func (f *Fake) jsonString(key, param string, form url.Values) string {
	var v string
	if err := json.Unmarshal([]byte(form.Get(param)), &v); err != nil {
		f.t.Errorf("dsmfake: %s %s is not a JSON string", key, param)
	}

	return v
}

func (f *Fake) snapshot(w http.ResponseWriter, method string, form url.Values) {
	name := f.jsonString("SYNO.Core.Share.Snapshot."+method, "name", form)
	if f.shareNamed(name) == nil {
		replyFail(w, codeShareNotFound)
		return
	}

	s := familyState(f, "extras", newExtrasState)

	switch method {
	case "list":
		if form.Get("version") != "2" {
			f.t.Errorf("dsmfake: SYNO.Core.Share.Snapshot.list version %s, the provider reads version 2", form.Get("version"))
		}

		items := make([]map[string]any, 0, len(s.snapshots[name]))
		for _, sn := range s.snapshots[name] {
			items = append(items, maps.Clone(sn))
		}

		replyOK(w, map[string]any{"snapshots": items, "total": len(items)})
	case "get_share_conf":
		replyOK(w, map[string]any{"enable_snapshot_browsing": false, "snapshot_local_time_format": true})
	}
}

// AddSnapshot adds a snapshot to a shared folder, as one taken in DSM: time
// is its name, such as GMT+01-2026.12.05-10.00.00.
func (f *Fake) AddSnapshot(share, time, desc string, locked bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := familyState(f, "extras", newExtrasState)
	s.snapshots[share] = append(s.snapshots[share], map[string]any{
		"time": time, "desc": desc, "lock": locked, "schedule_snapshot": false,
	})
}

func (f *Fake) recycleBin(w http.ResponseWriter, method string, form url.Values) {
	s := familyState(f, "extras", newExtrasState)

	switch method {
	case "start":
		if _, ok := form["id"]; !ok {
			f.neverSent("SYNO.Core.RecycleBin.start without id would empty every recycle bin")
			replyFail(w, 101)

			return
		}

		id := f.jsonString("SYNO.Core.RecycleBin.start", "id", form)
		if f.shareNamed(id) == nil {
			replyFail(w, codeRecycleBinNoShare)
			return
		}

		for p := range f.fs {
			if strings.HasPrefix(p, "/"+id+"/#recycle/") {
				delete(f.fs, p)
			}
		}

		s.recycleStart = append(s.recycleStart, id)
		s.cleaning = s.cleanReads
		replyOK(w, map[string]any{"is_cleaning": s.cleaning > 0})
	case "get":
		cleaning := s.cleaning > 0
		if cleaning {
			s.cleaning--
		}

		replyOK(w, map[string]any{"is_cleaning": cleaning})
	}
}

// codeRecycleBinNoShare answers a recycle-bin start for a shared folder DSM
// does not have.
const codeRecycleBinNoShare = 5801

// RecycleBinCleaning makes get answer is_cleaning for that many reads after
// each start.
func (f *Fake) RecycleBinCleaning(reads int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "extras", newExtrasState).cleanReads = reads
}

// RecycleBinStarts returns the shared folders whose recycle bins were
// emptied, in order.
func (f *Fake) RecycleBinStarts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), familyState(f, "extras", newExtrasState).recycleStart...)
}

func (f *Fake) permissionReport(w http.ResponseWriter, method string, form url.Values) {
	s := familyState(f, "extras", newExtrasState)
	key := "SYNO.Core.Share.PermissionReport." + method

	switch method {
	case "export":
		var folders []string
		if err := json.Unmarshal([]byte(form.Get("folders")), &folders); err != nil || len(folders) == 0 {
			f.t.Errorf("dsmfake: %s folders is not a JSON array of paths", key)
			replyFail(w, 101)

			return
		}

		// DSM starts the task whatever the paths; a save folder it cannot
		// find fails the task.
		savePath := f.aclNAS(f.jsonString(key, "save_path", form))

		s.nextTask++
		id := fmt.Sprintf("@administrators/permission_report%04d", s.nextTask)
		file := fmt.Sprintf("Synology_PermissionReport_%04d.csv", s.nextTask)
		s.reports[id] = &reportTask{folders: folders, savePath: savePath, file: file}
		replyOK(w, map[string]any{"task_id": id, "bg_taskid": fmt.Sprintf("permission_report%04d", s.nextTask)})
	case "export_status":
		task := s.reports[f.jsonString(key, "task_id", form)]
		switch {
		case task == nil:
			replyFail(w, 101)
			return
		case s.nextStatus != "":
			replyOK(w, map[string]any{"finish": false, "data": map[string]any{"status": s.nextStatus}})
			s.nextStatus = ""

			return
		case s.statusless > 0:
			replyOK(w, map[string]any{"finish": false})
			s.statusless--

			return
		case s.unsuccessful:
			replyOK(w, map[string]any{"finish": true, "success": false})
			s.unsuccessful = false

			return
		case task.stopped:
			replyOK(w, map[string]any{"data": map[string]any{"status": "cancelled"}})
			return
		case task.savePath == "":
			replyFail(w, codeReportFailed)
			return
		}

		// DSM 7.4.1 writes a small report before the first status read.
		f.fs[path.Join(task.savePath, task.file)] = &fsNode{data: []byte("report")}
		replyOK(w, map[string]any{"finish": true, "success": true, "auto_remove": false})
	case "export_stop":
		task := s.reports[f.jsonString(key, "task_id", form)]
		if task == nil {
			replyFail(w, 101)
			return
		}

		task.stopped = true
		replyOK(w, nil)
	}
}

// ReportStatusOnce makes the next permission-report status read answer
// status without finish, as DSM answers a task it ended some other way than
// writing the report; later reads answer as before.
func (f *Fake) ReportStatusOnce(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "extras", newExtrasState).nextStatus = status
}

// ReportStatusless makes that many of the next permission-report status reads
// answer neither finish nor a status, as a read before DSM started the task
// may.
func (f *Fake) ReportStatusless(reads int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "extras", newExtrasState).statusless = reads
}

// ReportFinishedWithoutSuccess makes the next permission-report status read
// answer finish with success false and no status, writing nothing; later
// reads answer as before. No recording shows DSM sending it; it is the one
// reply that tells a finished task from a written report.
func (f *Fake) ReportFinishedWithoutSuccess() {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "extras", newExtrasState).unsuccessful = true
}

// codeReportFailed answers the status of a report DSM could not write.
const codeReportFailed = 3304

// PermissionReports returns, for every export in order, the folders it covered,
// and whether its task was stopped, as "folder,folder:stopped".
func (f *Fake) PermissionReports() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	reports := familyState(f, "extras", newExtrasState).reports

	// The task ids are numbered in the order of the exports.
	var out []string
	for _, id := range sortedKeys(reports) {
		t := reports[id]
		out = append(out, fmt.Sprintf("%s:%t", strings.Join(t.folders, ","), t.stopped))
	}

	return out
}

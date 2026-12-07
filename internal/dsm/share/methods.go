// Package share is SYNO.Core.Share and the APIs around shared folders:
// SYNO.Core.Share.Permission (permissions), SYNO.Core.Storage.Volume (the
// volumes they live on), SYNO.Core.Share.Snapshot (their snapshots),
// SYNO.Core.RecycleBin (emptying a recycle bin) and
// SYNO.Core.Share.PermissionReport (permission reports).
package share

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	api           = "SYNO.Core.Share"
	permissionAPI = "SYNO.Core.Share.Permission"
	volumeAPI     = "SYNO.Core.Storage.Volume"
	snapshotAPI   = "SYNO.Core.Share.Snapshot"
	recycleBinAPI = "SYNO.Core.RecycleBin"
	reportAPI     = "SYNO.Core.Share.PermissionReport"
)

// ReportTaskScope is the write-guard scope of permission-report task ids.
const ReportTaskScope = reportAPI + ".task"

// Codes DSM answers on SYNO.Core.Share and SYNO.Core.Share.Permission.
const (
	// CodeNotFound answers a set, a delete or a permission call for a shared
	// folder that does not exist.
	CodeNotFound = 402
	// CodeVolumeRequired answers a set without vol_path.
	CodeVolumeRequired = 403
	// CodeRefused answers a write DSM will not accept, such as a description
	// over 64 characters. It is a refusal, never retried.
	CodeRefused = 3300
	// CodeExists answers a create for a name that is taken.
	CodeExists = 3301
	// CodeBusy answers a share write while another share operation runs. DSM
	// did not act, so the write may be sent again once a read shows it had no
	// effect. DSM 7.4.1 has not been seen to answer it.
	CodeBusy = 3328
	// CodeReportFailed answers a permission-report status read once DSM
	// failed to write the report, such as into a save folder that does not
	// exist or is given as a NAS path (DSM's "volume not found").
	CodeReportFailed = 3304
	// CodeRecycleBinNoShare answers a recycle-bin start for a shared folder
	// DSM does not have.
	CodeRecycleBinNoShare = 5801
	// CodePrincipalNotFound answers a permission set naming a user or group
	// DSM does not have.
	CodePrincipalNotFound = 3300
)

var (
	createCodes = map[int]string{
		CodeRefused: "DSM refused the request, for example a description over 64 characters, or compression without copy-on-write",
		CodeExists:  "a shared folder with this name already exists",
		CodeBusy:    "another shared-folder operation is running",
	}
	setCodes = map[int]string{
		CodeNotFound:       "no such shared folder",
		CodeVolumeRequired: "the request has no vol_path",
		CodeRefused:        "DSM refused the request, for example a description over 64 characters, or compression on a shared folder without copy-on-write",
		CodeBusy:           "another shared-folder operation is running",
	}
	deleteCodes = map[int]string{
		CodeNotFound: "no such shared folder",
		CodeBusy:     "another shared-folder operation is running",
	}
	snapshotCodes = map[int]string{
		CodeNotFound: "no such shared folder",
	}
	recycleBinCodes = map[int]string{
		CodeRecycleBinNoShare: "no such shared folder",
	}
	reportCodes = map[int]string{
		CodeReportFailed: "DSM could not write the report, for example into a folder that does not exist",
	}
	permissionCodes = map[int]string{
		CodeNotFound:          "no such shared folder",
		CodePrincipalNotFound: "DSM refused the permissions, for example for a user or group that does not exist",
	}
)

// The shared-folder methods. list returns every shared folder with the
// additional fields asked for. create and set take the name and a shareinfo
// JSON object that carries the name again with the settings, and answer
// {name}; set needs vol_path and keeps any setting it leaves out. delete takes
// a JSON array of names and answers no data.
var (
	MethodList = client.Method{API: api, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

	MethodCreate = client.Method{API: api, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: createCodes, Checks: []client.Check{{Param: "name", Is: client.IsName}}}
	MethodSet    = client.Method{API: api, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: setCodes, Checks: []client.Check{{Param: "name", Is: client.IsName}}}
	MethodDelete = client.Method{API: api, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: deleteCodes, Checks: []client.Check{{Param: "name", At: "[]", Is: client.IsName}}}
)

// The permission methods. list with action "enum" returns a row for every
// local principal of one type: name, is_readonly, is_writable, is_deny,
// is_admin (informational) and is_custom. set takes rows of the same shape
// for one shared folder and principal type, merges them (principals it does
// not name keep their access) and answers no data.
var (
	MethodPermissionList = client.Method{API: permissionAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: permissionCodes}
	MethodPermissionSet  = client.Method{API: permissionAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: permissionCodes, Checks: []client.Check{{Param: "name", Is: client.IsName}}}
)

// MethodVolumeList lists the volumes: {volumes: [...], total, offset}, each
// with volume_path, fs_type, volume_attribute, volume_quota_status, status,
// readonly, crashed and size_total_byte (a string). The provider never calls
// get, which answers a missing volume with 117, a code the client treats as
// transient.
var MethodVolumeList = client.Method{API: volumeAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

// The snapshot reads. list (version 2) takes the shared folder's name and
// answers {snapshots: [...], total}, each {time, desc, lock,
// schedule_snapshot}; get_share_conf answers the folder's snapshot settings.
// Both answer 402 for a shared folder DSM does not have.
var (
	MethodSnapshotList = client.Method{API: snapshotAPI, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead, Codes: snapshotCodes}
	MethodSnapshotConf = client.Method{API: snapshotAPI, Name: "get_share_conf", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: snapshotCodes}
)

// The recycle-bin methods. start with id, a shared folder's name, empties
// that folder's recycle bin in the background and answers {is_cleaning};
// start without id would empty every shared folder's, so the guard requires
// id. get answers {is_cleaning} for every cleanup DSM runs, not one
// folder's.
var (
	MethodRecycleBinStart = client.Method{API: recycleBinAPI, Name: "start", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: recycleBinCodes, Checks: []client.Check{{Param: "id", Is: client.IsName}}}
	MethodRecycleBinGet = client.Method{API: recycleBinAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
)

// The permission-report methods. export takes folders (paths on the volume,
// each ending in /* for the whole tree) and save_path (the folder's path on
// the volume too, as DSM's folder chooser gives it) and answers {task_id,
// bg_taskid}; it starts the task whatever the paths. export_status polls it:
// {finish, data: {status, output}} while it runs, {finish: true, success:
// true} once the report is written (Synology_PermissionReport_<time>.csv in
// the save folder), and an error (CodeReportFailed for a save folder that
// does not exist or is not a path on a volume) once it failed. export_stop
// ends the task, also after it finished, as DSM's own dialog does; a stopped
// task's status reads cancelled.
var (
	MethodReportExport = client.Method{API: reportAPI, Name: "export", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: reportCodes, Timeout: 5 * time.Minute,
		Checks: []client.Check{{Param: "save_path", Is: client.IsRealPath}, {Param: "folders", At: "[]", Is: client.IsRealPath}}}
	MethodReportStatus = client.Method{API: reportAPI, Name: "export_status", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: reportCodes}
	MethodReportStop   = client.Method{API: reportAPI, Name: "export_stop", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: reportCodes, Checks: []client.Check{{Param: "task_id", Is: client.IsSeenID, Scope: ReportTaskScope}}}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodList, MethodCreate, MethodSet, MethodDelete, MethodPermissionList, MethodPermissionSet,
	MethodVolumeList, MethodSnapshotList, MethodSnapshotConf, MethodRecycleBinStart, MethodRecycleBinGet,
	MethodReportExport, MethodReportStatus, MethodReportStop,
}

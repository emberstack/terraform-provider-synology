// Package filestation is SYNO.FileStation: folders and files inside shared
// folders, their digests and sizes, renames and moves, recursive deletes,
// sharing links and ISO mounts.
package filestation

import "github.com/emberstack/terraform-provider-synology/internal/client"

// Codes DSM answers on SYNO.FileStation.
const (
	// CodeBadParameter answers Upload when DSM could not use its parameters,
	// and Sharing.delete of an id DSM does not have.
	CodeBadParameter = 401
	// CodeNotFound marks a getinfo entry for a missing path, and answers an
	// upload into a missing folder. As a per-path code of CreateFolder,
	// Rename or CopyMove it means the path or the parent folder is missing.
	CodeNotFound = 408
	// CodeExists is the per-path code of CreateFolder and Rename for a name
	// that is taken.
	CodeExists = 414
	// CodeNoPrivilege and CodeNoPrivilegeOther answer a write the signed-in
	// account may not make. Sharing.create answers CodeNoPrivilege for a path
	// its shared folder does not have, and CodeNotFound when the shared folder
	// is missing.
	CodeNoPrivilege      = 407
	CodeNoPrivilegeOther = 409
	// CodeReadOnly answers CheckPermission.write in a read-only file system,
	// such as a mounted ISO image.
	CodeReadOnly = 411
	// CodeNoFile answers MD5.start for a path that is not a file DSM can
	// read, such as a missing one.
	CodeNoFile = 418
	// CodeMountPoint is what a recursive delete of a mount point fails with.
	CodeMountPoint = 421
	// CodeMountFailed answers mount_iso when DSM could not mount the image.
	CodeMountFailed = 426
	// CodeUnmountFailed answers unmount of a folder that is not a mount
	// point.
	CodeUnmountFailed = 424
	// CodeNotEmpty answers mount_iso on a folder that is not empty, or that
	// is a mount point already.
	CodeNotEmpty = 441
	// CodeMountNoPath answers mount_iso and unmount when the image or the
	// mount point is missing.
	CodeMountNoPath = 1811
	// CodeNoSuchTask answers a status call for a task DSM does not have: it
	// never existed, or DSM dropped it after reporting it finished once.
	CodeNoSuchTask = 599
	// CodeDeleteFailed answers a delete DSM refused, such as a non-recursive
	// delete of a folder that is not empty.
	CodeDeleteFailed = 900
	// CodeMoveFailed answers CopyMove.start when the move cannot start; the
	// per-path code says why, such as CodeMoveConflict.
	CodeMoveFailed = 1001
	// CodeMoveNoDestination answers CopyMove.start when the destination
	// folder is missing (per-path CodeNotFound).
	CodeMoveNoDestination = 1002
	// CodeMoveConflict is CopyMove's per-path code for a name the destination
	// already has, and for a folder moved into itself.
	CodeMoveConflict = 1003
	// CodeCreateFailed answers a CreateFolder that failed; the per-path code
	// says why.
	CodeCreateFailed = 1100
	// CodeRenameFailed answers a Rename that failed; the per-path code says
	// why: CodeExists or CodeNotFound.
	CodeRenameFailed = 1200
)

// The methods. Paths are NAS paths that start with a shared folder.
//
// getinfo answers a missing path with an entry carrying CodeNotFound, also
// for every path under a shared folder that is missing or unmounted. list
// reports the full total even with a limit of 1. CreateFolder with
// force_parent answers an existing folder with success. Upload is a multipart
// POST whose values DSM reads as plain text and which needs the session id in
// the id cookie; with overwrite=false it skips an existing file and says so.
// Download answers with the file as an attachment, an HTML 404 page for a
// missing file and an archive for a folder. Delete reports success for a
// missing path.
//
// MD5, DirSize, CopyMove and Delete.start run as tasks: start answers a
// taskid, and status reports progress until it answers finished. DSM drops a
// task once status has reported it finished, so the next status call answers
// CodeNoSuchTask; a status reply that is lost is decided by reading the
// paths. MD5 and DirSize change nothing and are reads. A recursive delete
// moves the content to the shared folder's #recycle when its recycle bin is
// on.
//
// DirSize.start starts for any path: a file counts as itself, a missing path
// as nothing, and below a missing shared folder the task finishes with a
// CodeNotFound error.
//
// CopyMove.start with overwrite left out refuses a name the destination
// already has (CodeMoveFailed with per-path CodeMoveConflict); with overwrite
// false, DSM skips it silently, so the provider never sends overwrite. A
// move into the folder's own subtree starts, then finishes with errors. A
// rename or move keeps a file's or folder's crtime, also to another shared
// folder on the same volume; whether a move to another volume, which copies,
// keeps it was not recorded.
//
// A sharing link's id is the last segment of its URL: whoever has the id
// can open a link that has no password or user protection. Sharing.list
// without filter_type lists every link and file request, and its total
// counts them all; with filter_type its total still counts every link, so
// only the unfiltered list is complete. edit sets every field it is given and
// resets the expiry dates and access limit it is not given; it answers
// success for an id DSM does not have. delete answers CodeBadParameter for an
// id DSM does not have.
//
// mount_iso needs an empty folder. Mount.List.get lists ISO mounts with
// volume paths; File Station shows the mount point read-only.
var (
	MethodGetInfo = client.Method{API: "SYNO.FileStation.List", Name: "getinfo", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodList    = client.Method{API: "SYNO.FileStation.List", Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}

	MethodCreateFolder = client.Method{
		API: "SYNO.FileStation.CreateFolder", Name: "create", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: map[int]string{CodeCreateFailed: "DSM could not create the folder: per-path code 414 means it exists, 408 that its parent is missing"},
		Checks: []client.Check{
			{Param: "folder_path", At: "[]", Is: client.IsNASPath, Depth: 1},
			{Param: "name", At: "[]", Is: client.IsLeaf},
		},
	}
	MethodUpload = client.Method{
		API: "SYNO.FileStation.Upload", Name: "upload", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: map[int]string{
			CodeBadParameter: "DSM could not use the upload's parameters",
			CodeNotFound:     "no such folder to upload into",
			CodeExists:       "a file with this name already exists",
		},
		Checks:        []client.Check{{Param: "path", Is: client.IsNASPath, Depth: 1}},
		SessionCookie: true,
	}
	MethodDownload = client.Method{API: "SYNO.FileStation.Download", Name: "download", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodDelete   = client.Method{
		API: "SYNO.FileStation.Delete", Name: "delete", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes:  map[int]string{CodeDeleteFailed: "DSM could not delete the path, for example a folder that is not empty"},
		Checks: []client.Check{{Param: "path", At: "[]", Is: client.IsNASPath, Depth: 2}},
	}

	// MethodDeleteStart deletes in the background; with recursive, a folder
	// and everything in it.
	MethodDeleteStart = client.Method{
		API: "SYNO.FileStation.Delete", Name: "start", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes:  map[int]string{CodeDeleteFailed: "DSM could not delete the path"},
		Checks: []client.Check{{Param: "path", At: "[]", Is: client.IsNASPath, Depth: 2}},
	}
	MethodDeleteStatus = client.Method{API: "SYNO.FileStation.Delete", Name: "status", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{CodeNoSuchTask: "no such task"}}

	MethodMD5Start = client.Method{API: "SYNO.FileStation.MD5", Name: "start", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{CodeNoFile: "no such file to digest"}}
	MethodMD5Status = client.Method{API: "SYNO.FileStation.MD5", Name: "status", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{CodeNoSuchTask: "no such task"}}
	MethodDirSizeStart  = client.Method{API: "SYNO.FileStation.DirSize", Name: "start", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodDirSizeStatus = client.Method{API: "SYNO.FileStation.DirSize", Name: "status", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{CodeNoSuchTask: "no such task"}}

	// MethodCheckWrite is DSM's upload pre-check. It writes nothing: it
	// answers whether the signed-in account could write the name into the
	// folder. It answers success for a folder that does not exist.
	MethodCheckWrite = client.Method{API: "SYNO.FileStation.CheckPermission", Name: "write", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{CodeReadOnly: "the file system is read-only", CodeNoPrivilege: "not enough privilege", CodeNoPrivilegeOther: "not enough privilege"}}

	MethodRename = client.Method{
		API: "SYNO.FileStation.Rename", Name: "rename", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: map[int]string{CodeRenameFailed: "DSM could not rename the path: per-path code 414 means the new name is taken, 408 that the path is missing"},
		Checks: []client.Check{
			{Param: "path", At: "[]", Is: client.IsNASPath, Depth: 2},
			{Param: "name", At: "[]", Is: client.IsLeaf},
		},
	}
	MethodCopyMoveStart = client.Method{
		API: "SYNO.FileStation.CopyMove", Name: "start", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: map[int]string{
			CodeMoveFailed:        "DSM could not start the move: per-path code 1003 means the destination already has that name",
			CodeMoveNoDestination: "the destination folder is missing",
		},
		Checks: []client.Check{
			{Param: "path", At: "[]", Is: client.IsNASPath, Depth: 2},
			{Param: "dest_folder_path", Is: client.IsNASPath, Depth: 1},
		},
	}
	MethodCopyMoveStatus = client.Method{API: "SYNO.FileStation.CopyMove", Name: "status", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{CodeNoSuchTask: "no such task"}}

	MethodSharingList   = client.Method{API: "SYNO.FileStation.Sharing", Name: "list", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSharingCreate = client.Method{
		API: "SYNO.FileStation.Sharing", Name: "create", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "path", At: "[]", Is: client.IsNASPath, Depth: 1}},
	}
	MethodSharingEdit = client.Method{
		API: "SYNO.FileStation.Sharing", Name: "edit", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "id", At: "[]", Is: client.IsSeenID}},
	}
	MethodSharingDelete = client.Method{
		API: "SYNO.FileStation.Sharing", Name: "delete", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes:  map[int]string{CodeBadParameter: "no such sharing link"},
		Checks: []client.Check{{Param: "id", At: "[]", Is: client.IsSeenID}},
	}

	MethodMountISO = client.Method{
		API: "SYNO.FileStation.Mount", Name: "mount_iso", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes: map[int]string{CodeMountFailed: "DSM could not mount the image", CodeNotEmpty: "the mount point is not empty", CodeMountNoPath: "the image or the mount point is missing"},
		Checks: []client.Check{
			{Param: "mount_point", Is: client.IsNASPath, Depth: 2},
			{Param: "source", Is: client.IsNASPath, Depth: 2},
		},
	}
	MethodUnmount = client.Method{
		API: "SYNO.FileStation.Mount", Name: "unmount", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Codes:  map[int]string{CodeUnmountFailed: "the folder is not a mount point", CodeMountNoPath: "the mount point is missing"},
		Checks: []client.Check{{Param: "mount_point", Is: client.IsNASPath, Depth: 2}},
	}
	MethodMountList = client.Method{API: "SYNO.FileStation.Mount.List", Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodGetInfo, MethodList, MethodCreateFolder, MethodUpload, MethodDownload, MethodDelete, MethodDeleteStart, MethodDeleteStatus,
	MethodMD5Start, MethodMD5Status, MethodCheckWrite, MethodDirSizeStart, MethodDirSizeStatus, MethodRename, MethodCopyMoveStart, MethodCopyMoveStatus,
	MethodSharingList, MethodSharingCreate, MethodSharingEdit, MethodSharingDelete, MethodMountISO, MethodUnmount, MethodMountList,
}

// SharingScope is the write guard's scope for sharing-link ids.
const SharingScope = "SYNO.FileStation.Sharing"

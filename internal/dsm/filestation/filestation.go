package filestation

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Entry is one file or folder as getinfo returns it. Fields DSM did not
// report are nil.
type Entry struct {
	Path     string
	IsDir    bool
	RealPath string
	// Size is the file's size in bytes. For a folder it is the size of the
	// folder's own directory entry, not of its content.
	Size *int64
	// Owner and Group are the owning user and group by name, UID and GID by
	// number.
	Owner, Group *string
	UID, GID     *int64
	// Posix is the POSIX mode as DSM reports it: octal digits read as a
	// decimal number, such as 755.
	Posix *int64
	// ACLMode reports whether the path uses Windows ACLs.
	ACLMode *bool
	// Writable is whether the signed-in account may write to the path.
	Writable *bool
	// Unix seconds: last access, last modification, last change of
	// metadata, and creation.
	ATime, MTime, CTime, CrTime *int64
	// MountPointType is empty for an ordinary path and names the mount kind
	// on a mount point.
	MountPointType *string
}

// CheckPath returns why p cannot be a managed NAS path, or "": it must be
// absolute and clean, without a backslash or NUL, and name something inside a
// shared folder, not the shared folder itself.
func CheckPath(p string) string {
	if why := client.CheckNASPath(p); why != "" {
		return why
	}

	if len(client.NASPathSegments(p)) < 2 {
		return "must name something inside a shared folder, such as /share/folder, not the shared folder itself"
	}

	return ""
}

// Split returns the folder p lies in and its last segment.
func Split(p string) (string, string) {
	return path.Dir(p), path.Base(p)
}

// ShareRoot returns the path of the shared folder p lies in, such as /share.
func ShareRoot(p string) string {
	return "/" + client.NASPathSegments(p)[0]
}

// Within reports whether p is root or lies below it.
func Within(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+"/")
}

// statAdditional are the additional fields Stat asks for.
var statAdditional = []string{"real_path", "size", "owner", "time", "perm", "mount_point_type"}

// getinfoFile is one entry of a getinfo reply.
type getinfoFile struct {
	Path       *string `json:"path"`
	IsDir      *bool   `json:"isdir"`
	Code       int     `json:"code"`
	Additional struct {
		RealPath string `json:"real_path"`
		Size     *int64 `json:"size"`
		Owner    struct {
			User  *string `json:"user"`
			Group *string `json:"group"`
			UID   *int64  `json:"uid"`
			GID   *int64  `json:"gid"`
		} `json:"owner"`
		Time struct {
			ATime  *int64 `json:"atime"`
			MTime  *int64 `json:"mtime"`
			CTime  *int64 `json:"ctime"`
			CrTime *int64 `json:"crtime"`
		} `json:"time"`
		Perm struct {
			Posix   *int64 `json:"posix"`
			ACLMode *bool  `json:"is_acl_mode"`
			ACL     struct {
				Write *bool `json:"write"`
			} `json:"acl"`
		} `json:"perm"`
		MountPointType *string `json:"mount_point_type"`
	} `json:"additional"`
}

// getinfo returns DSM's entries for paths, in their order: found=false for
// a path DSM reports missing.
func getinfo(ctx context.Context, c *client.Client, paths []string) ([]Entry, []bool, error) {
	var data struct {
		Files []getinfoFile `json:"files"`
	}

	if err := c.Call(ctx, MethodGetInfo, client.Params{"path": paths, "additional": statAdditional}, &data); err != nil {
		return nil, nil, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodGetInfo.API, Method: MethodGetInfo.Name, What: what}
	}

	if len(data.Files) != len(paths) {
		return nil, nil, unexpected("getinfo did not return one entry per path")
	}

	entries, found := make([]Entry, len(paths)), make([]bool, len(paths))

	for i, f := range data.Files {
		switch {
		case f.Code == CodeNotFound:
			continue
		case f.Code != 0:
			return nil, nil, &client.APIError{API: MethodGetInfo.API, Method: MethodGetInfo.Name, Version: MethodGetInfo.Versions[0], Code: f.Code}
		case f.Path == nil || f.IsDir == nil:
			return nil, nil, unexpected("a getinfo entry lacks its path or isdir")
		case *f.Path != paths[i]: //nolint:gosec // len(data.Files) == len(paths), checked above.
			return nil, nil, unexpected("getinfo returned a different path from the one asked for")
		}

		a := f.Additional
		entries[i], found[i] = Entry{
			Path: *f.Path, IsDir: *f.IsDir, RealPath: a.RealPath, Size: a.Size,
			Owner: a.Owner.User, Group: a.Owner.Group, UID: a.Owner.UID, GID: a.Owner.GID,
			Posix: a.Perm.Posix, ACLMode: a.Perm.ACLMode, Writable: a.Perm.ACL.Write,
			ATime: a.Time.ATime, MTime: a.Time.MTime, CTime: a.Time.CTime, CrTime: a.Time.CrTime,
			MountPointType: a.MountPointType,
		}, true
	}

	return entries, found, nil
}

// Stat returns the entry at p, or found=false when DSM reports it missing.
// DSM reports every path under a missing or unmounted shared folder missing
// too, so a missing p says nothing about p unless ShareRoot(p) is there.
func Stat(ctx context.Context, c *client.Client, p string) (Entry, bool, error) {
	entries, found, err := getinfo(ctx, c, []string{p})
	if err != nil {
		return Entry{}, false, err
	}

	return entries[0], found[0], nil
}

// listPage and statBatch bound one list and one getinfo request of Entries.
const (
	listPage  = 1000
	statBatch = 100
)

// Entries returns the entries folder holds, with the fields Stat reads. A
// path that went missing between the list and the read is left out.
func Entries(ctx context.Context, c *client.Client, folder string) ([]Entry, error) {
	var paths []string

	for {
		var data struct {
			Files []struct {
				Path *string `json:"path"`
			} `json:"files"`
			Total *int `json:"total"`
		}

		if err := c.Call(ctx, MethodList, client.Params{"folder_path": folder, "offset": len(paths), "limit": listPage}, &data); err != nil {
			return nil, err
		}

		if data.Total == nil {
			return nil, &client.UnexpectedReplyError{API: MethodList.API, Method: MethodList.Name, What: "list reply has no total"}
		}

		for _, f := range data.Files {
			if f.Path == nil {
				return nil, &client.UnexpectedReplyError{API: MethodList.API, Method: MethodList.Name, What: "a list entry lacks its path"}
			}

			paths = append(paths, *f.Path)
		}

		if len(data.Files) == 0 || len(paths) >= *data.Total {
			break
		}
	}

	var out []Entry

	for len(paths) > 0 {
		n := min(len(paths), statBatch)

		entries, found, err := getinfo(ctx, c, paths[:n])
		if err != nil {
			return nil, err
		}

		for i, e := range entries {
			if found[i] {
				out = append(out, e)
			}
		}

		paths = paths[n:]
	}

	return out, nil
}

// Count returns how many entries folder holds.
func Count(ctx context.Context, c *client.Client, folder string) (int, error) {
	var data struct {
		Total *int `json:"total"`
	}

	if err := c.Call(ctx, MethodList, client.Params{"folder_path": folder, "offset": 0, "limit": 1}, &data); err != nil {
		return 0, err
	}

	if data.Total == nil {
		return 0, &client.UnexpectedReplyError{API: MethodList.API, Method: MethodList.Name, What: "list reply has no total"}
	}

	return *data.Total, nil
}

// Download returns the content of the file p, refusing one over
// client.MaxTransferBytes. Callers check that p is a file first: DSM
// downloads a folder as an archive.
func Download(ctx context.Context, c *client.Client, p string) ([]byte, error) {
	return c.CallDownload(ctx, MethodDownload, client.Params{"path": []string{p}, "mode": "download"}, client.MaxTransferBytes)
}

// MD5 returns the lowercase hex MD5 digest of the file p, computed by DSM,
// waiting up to budget. A task DSM drops before reporting it (its status
// reply lost) is started once more within the budget.
func MD5(ctx context.Context, c *client.Client, p string, budget time.Duration) (string, error) {
	deadline := time.Now().Add(budget)

	for attempt := 0; ; attempt++ {
		var started struct {
			TaskID *string `json:"taskid"`
		}

		if err := c.Call(ctx, MethodMD5Start, client.Params{"file_path": p}, &started); err != nil {
			return "", err
		}

		if started.TaskID == nil {
			return "", &client.UnexpectedReplyError{API: MethodMD5Start.API, Method: MethodMD5Start.Name, What: "the reply has no taskid"}
		}

		status, err := WaitTask(ctx, c, MethodMD5Status, *started.TaskID, time.Until(deadline))
		if IsTaskGone(err) && attempt == 0 && time.Now().Before(deadline) {
			continue
		}

		if err != nil {
			return "", err
		}

		sum := status.String("md5")
		if sum == nil || !isHexMD5(*sum) {
			return "", &client.UnexpectedReplyError{API: MethodMD5Status.API, Method: MethodMD5Status.Name, What: "a finished task has no MD5 digest"}
		}

		return strings.ToLower(*sum), nil
	}
}

func isHexMD5(s string) bool {
	if len(s) != 32 {
		return false
	}

	for _, r := range strings.ToLower(s) {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}

	return true
}

// DirSize is what DSM counts below a folder: the bytes of every file, and
// how many files and folders there are (the folder itself not included).
type DirSize struct {
	Bytes, Files, Folders int64
}

// FolderSize counts what lies below the folder p, waiting up to budget.
func FolderSize(ctx context.Context, c *client.Client, p string, budget time.Duration) (DirSize, error) {
	deadline := time.Now().Add(budget)

	for attempt := 0; ; attempt++ {
		var started struct {
			TaskID *string `json:"taskid"`
		}

		if err := c.Call(ctx, MethodDirSizeStart, client.Params{"path": p}, &started); err != nil {
			return DirSize{}, err
		}

		if started.TaskID == nil {
			return DirSize{}, &client.UnexpectedReplyError{API: MethodDirSizeStart.API, Method: MethodDirSizeStart.Name, What: "the reply has no taskid"}
		}

		status, err := WaitTask(ctx, c, MethodDirSizeStatus, *started.TaskID, time.Until(deadline))
		if IsTaskGone(err) && attempt == 0 && time.Now().Before(deadline) {
			continue
		}

		if err != nil {
			return DirSize{}, err
		}

		size, files, dirs := status.Int("total_size"), status.Int("num_file"), status.Int("num_dir")
		if size == nil || files == nil || dirs == nil {
			return DirSize{}, &client.UnexpectedReplyError{API: MethodDirSizeStatus.API, Method: MethodDirSizeStatus.Name, What: "a finished task lacks its counts"}
		}

		return DirSize{Bytes: *size, Files: *files, Folders: *dirs}, nil
	}
}

// CanWrite reports whether the signed-in account could write a file named
// name into folder, from DSM's upload pre-check, which writes nothing. With
// overwrite, an existing file of that name counts as writable. DSM answers a
// folder that does not exist as writable, so callers check it exists first.
func CanWrite(ctx context.Context, c *client.Client, folder, name string, overwrite bool) (bool, error) {
	err := c.Call(ctx, MethodCheckWrite, client.Params{"path": folder, "filename": name, "overwrite": overwrite}, nil)

	switch client.ErrorCode(err) {
	case 0:
		return err == nil, err
	case 105, CodeNoPrivilege, CodeNoPrivilegeOther, CodeReadOnly:
		return false, nil
	}

	return false, err
}

package filestation

import (
	"context"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// CreateFolder creates the folder p. With parents, missing parent folders are
// created too.
func CreateFolder(ctx context.Context, c *client.Client, p string, parents bool) error {
	parent, name := Split(p)

	return c.Call(ctx, MethodCreateFolder, client.Params{"folder_path": []string{parent}, "name": []string{name}, "force_parent": parents}, nil)
}

// Upload writes content to the file p. Without overwrite, an existing file is
// left alone and skipped reports so. With parents, missing parent folders are
// created.
func Upload(ctx context.Context, c *client.Client, p string, content []byte, overwrite, parents bool) (skipped bool, err error) {
	folder, name := Split(p)

	var data struct {
		Skipped *bool `json:"blSkip"`
	}

	err = c.CallUpload(ctx, MethodUpload, client.Params{"path": folder, "create_parents": parents, "overwrite": overwrite}, name, content, &data)
	if err != nil {
		return false, err
	}

	if data.Skipped == nil {
		return false, &client.UnexpectedReplyError{API: MethodUpload.API, Method: MethodUpload.Name, What: "upload reply has no blSkip"}
	}

	return *data.Skipped, nil
}

// Delete deletes the file or empty folder p. It is never recursive: DSM
// refuses a folder that is not empty with CodeDeleteFailed. DSM reports
// success for a missing path, so callers confirm by reading.
func Delete(ctx context.Context, c *client.Client, p string) error {
	return c.Call(ctx, MethodDelete, client.Params{"path": []string{p}, "recursive": false}, nil)
}

// Rename gives the file or folder p the name name, in the same folder. DSM
// answers CodeRenameFailed with per-path CodeExists when the name is taken.
func Rename(ctx context.Context, c *client.Client, p, name string) error {
	return c.Call(ctx, MethodRename, client.Params{"path": []string{p}, "name": []string{name}}, nil)
}

// Move moves the file or folder p into the folder dest, keeping its name,
// and waits up to budget for DSM to finish. overwrite is never sent, so a
// name the destination already has is refused before anything moves. A
// TaskGoneError or TaskTimeoutError leaves the outcome to a read.
func Move(ctx context.Context, c *client.Client, p, dest string, budget time.Duration) error {
	var started struct {
		TaskID *string `json:"taskid"`
	}

	err := c.Call(ctx, MethodCopyMoveStart, client.Params{
		"path": []string{p}, "dest_folder_path": dest, "remove_src": true, "accurate_progress": false,
	}, &started)
	if err != nil {
		return err
	}

	if started.TaskID == nil {
		return &client.UnexpectedReplyError{API: MethodCopyMoveStart.API, Method: MethodCopyMoveStart.Name, What: "the reply has no taskid"}
	}

	_, err = WaitTask(ctx, c, MethodCopyMoveStatus, *started.TaskID, budget)

	return err
}

// DeleteRecursive deletes the folder p and everything in it, waiting up to
// budget for DSM to finish. With the shared folder's recycle bin on, DSM
// moves the content there. DSM reports success for a missing path, so
// callers confirm by reading.
func DeleteRecursive(ctx context.Context, c *client.Client, p string, budget time.Duration) error {
	var started struct {
		TaskID *string `json:"taskid"`
	}

	err := c.Call(ctx, MethodDeleteStart, client.Params{"path": []string{p}, "recursive": true, "accurate_progress": false}, &started)
	if err != nil {
		return err
	}

	if started.TaskID == nil {
		return &client.UnexpectedReplyError{API: MethodDeleteStart.API, Method: MethodDeleteStart.Name, What: "the reply has no taskid"}
	}

	_, err = WaitTask(ctx, c, MethodDeleteStatus, *started.TaskID, budget)

	return err
}

package share

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// EmptyRecycleBin starts emptying one shared folder's recycle bin. DSM does
// the work in the background; RecycleBinCleaning reports when it is done.
// The request always names the folder: without one, DSM empties every
// shared folder's recycle bin.
func EmptyRecycleBin(ctx context.Context, c *client.Client, share string) error {
	if share == "" {
		return &client.RequestError{API: MethodRecycleBinStart.API, Method: MethodRecycleBinStart.Name, What: "no shared folder named"}
	}

	return c.Call(ctx, MethodRecycleBinStart, client.Params{"id": share}, nil)
}

// RecycleBinCleaning reports whether DSM is emptying any recycle bin: the
// flag is global, not per shared folder.
func RecycleBinCleaning(ctx context.Context, c *client.Client) (bool, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodRecycleBinGet, client.Params{}, &data); err != nil {
		return false, err
	}

	cleaning := data.Bool("is_cleaning")
	if cleaning == nil {
		return false, &client.UnexpectedReplyError{API: MethodRecycleBinGet.API, Method: MethodRecycleBinGet.Name, What: "the reply has no is_cleaning"}
	}

	return *cleaning, nil
}

// ReportTask is a permission report DSM is writing.
type ReportTask struct {
	ID   string
	BgID string
}

// ExportReport starts a permission report of folders (paths on the volume,
// each ending in /* for its whole tree) into the folder savePath (a path on
// the volume too). share names the shared folder savePath lies in; the task id is
// registered with the write guard under it.
func ExportReport(ctx context.Context, c *client.Client, folders []string, savePath, share string) (ReportTask, error) {
	var data dsm.Object

	err := c.Call(ctx, MethodReportExport, client.Params{"folders": folders, "save_path": savePath}, &data)
	if err != nil {
		return ReportTask{}, err
	}

	id := data.String("task_id")
	if id == nil || *id == "" {
		return ReportTask{}, &client.UnexpectedReplyError{API: MethodReportExport.API, Method: MethodReportExport.Name, What: "the reply has no task_id"}
	}

	c.SeeID(ReportTaskScope, *id, share)

	task := ReportTask{ID: *id}
	if bg := data.String("bg_taskid"); bg != nil {
		task.BgID = *bg
	}

	return task, nil
}

// ReportState is what DSM says of a permission-report task.
type ReportState struct {
	// Done is set once DSM no longer works on the task: it finished, or it
	// names a status other than initializing and scanning, the only ones
	// DSM's own dialog keeps polling at. A reply that names none, as one
	// read before DSM started the task may, is not final: the dialog never
	// polls that early.
	Done bool
	// Written is set when DSM reports the report written: the status
	// success, or finish with success.
	Written bool
	// Status is DSM's word for the task: initializing, scanning, success,
	// cancelled for a stopped task, or another; empty when DSM gives none.
	Status string
}

// ReportStatus reads a report task. A report DSM could not write answers with
// an error, such as CodeReportFailed.
func ReportStatus(ctx context.Context, c *client.Client, id string) (ReportState, error) {
	var data struct {
		Finish  *bool      `json:"finish"`
		Success *bool      `json:"success"`
		Data    dsm.Object `json:"data"`
	}

	if err := c.Call(ctx, MethodReportStatus, client.Params{"task_id": id}, &data); err != nil {
		return ReportState{}, err
	}

	s := ReportState{}
	if status := data.Data.String("status"); status != nil {
		s.Status = *status
	}

	finished := data.Finish != nil && *data.Finish
	s.Written = s.Status == "success" || (finished && data.Success != nil && *data.Success)
	s.Done = finished || s.Written || (s.Status != "" && s.Status != "initializing" && s.Status != "scanning")

	return s, nil
}

// StopReport ends a report task, as DSM's dialog does once the report is
// written or to cancel it.
func StopReport(ctx context.Context, c *client.Client, task ReportTask) error {
	return c.Call(ctx, MethodReportStop, client.Params{"task_id": task.ID, "bg_taskid": task.BgID}, nil)
}

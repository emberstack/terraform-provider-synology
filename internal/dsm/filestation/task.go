package filestation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// taskWaits are the pauses between status calls: 0.5, 1, 2 and 4 s, then
// every 5 s.
var taskWaits = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second}

// TaskGoneError reports a task DSM no longer has: it answered CodeNoSuchTask,
// as it does once status has reported the task finished, so a status reply
// that was lost makes the outcome unknown. Callers decide by reading.
type TaskGoneError struct {
	API string
}

func (e *TaskGoneError) Error() string {
	return e.API + ": DSM no longer has the task, so its outcome was not reported; it is decided by reading"
}

// SafeError marks the message as free of secrets.
func (e *TaskGoneError) SafeError() {}

// IsTaskGone reports whether err is a TaskGoneError.
func IsTaskGone(err error) bool {
	var gone *TaskGoneError
	return errors.As(err, &gone)
}

// TaskFailedError reports a task that finished with errors: the codes DSM
// gave, one per failed path.
type TaskFailedError struct {
	API   string
	Codes []int
}

func (e *TaskFailedError) Error() string {
	return fmt.Sprintf("%s: the task finished with errors, DSM codes %v", e.API, e.Codes)
}

// SafeError marks the message as free of secrets: it holds codes only.
func (e *TaskFailedError) SafeError() {}

// TaskTimeoutError reports a task still running when the wait ended. DSM
// keeps running it.
type TaskTimeoutError struct {
	API  string
	Wait time.Duration
}

func (e *TaskTimeoutError) Error() string {
	return fmt.Sprintf("%s: the task was still running after %s; DSM keeps running it", e.API, e.Wait.Round(time.Second))
}

// SafeError marks the message as free of secrets.
func (e *TaskTimeoutError) SafeError() {}

// WaitTask polls status for taskid until DSM reports it finished, and returns
// that last status. A task that finished with errors, a FAIL status or
// progress -1 is a TaskFailedError; CodeNoSuchTask is a TaskGoneError; a task
// still running after budget is a TaskTimeoutError.
func WaitTask(ctx context.Context, c *client.Client, status client.Method, taskid string, budget time.Duration) (dsm.Object, error) {
	start := time.Now()
	deadline := start.Add(budget)

	for attempt := 0; ; attempt++ {
		var raw json.RawMessage

		err := c.Call(ctx, status, client.Params{"taskid": taskid}, &raw)
		if client.ErrorCode(err) == CodeNoSuchTask {
			return nil, &TaskGoneError{API: status.API}
		}

		if err != nil {
			return nil, err
		}

		var o dsm.Object
		if err := json.Unmarshal(raw, &o); err != nil || o == nil {
			return nil, &client.UnexpectedReplyError{API: status.API, Method: status.Name, What: "the task status is not an object"}
		}

		finished := o.Bool("finished")
		if finished == nil {
			return nil, &client.UnexpectedReplyError{API: status.API, Method: status.Name, What: "the task status has no finished flag"}
		}

		if *finished {
			if codes, failed := taskErrors(o); failed {
				return o, &TaskFailedError{API: status.API, Codes: codes}
			}

			return o, nil
		}

		wait := 5 * time.Second
		if attempt < len(taskWaits) {
			wait = taskWaits[attempt]
		}

		if time.Now().Add(wait).After(deadline) {
			return nil, &TaskTimeoutError{API: status.API, Wait: time.Since(start)}
		}

		select {
		case <-ctx.Done():
			return nil, &TaskTimeoutError{API: status.API, Wait: time.Since(start)}
		case <-time.After(wait):
		}
	}
}

// taskErrors returns the codes of a finished task's errors, and whether it
// failed.
func taskErrors(o dsm.Object) ([]int, bool) {
	var codes []int

	if raw, ok := o["errors"]; ok {
		var items []struct {
			Code int `json:"code"`
		}

		if json.Unmarshal(raw, &items) == nil {
			for _, item := range items {
				codes = append(codes, item.Code)
			}
		}
	}

	failed := len(codes) > 0
	if s := o.String("status"); s != nil && *s == "FAIL" {
		failed = true
	}

	if s := o.String("result"); s != nil && *s == "fail" {
		failed = true
	}

	if p := o.Int("progress"); p != nil && *p == -1 {
		failed = true
	}

	return codes, failed
}

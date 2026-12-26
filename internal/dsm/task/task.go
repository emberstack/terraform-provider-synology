package task

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// RootOwner is the owner of a task that runs as root.
const RootOwner = "root"

// IsRoot reports whether owner names root as DSM may match account names:
// whatever its case, and with surrounding spaces.
func IsRoot(owner string) bool {
	return strings.EqualFold(strings.TrimSpace(owner), RootOwner)
}

// confirmLock is the dsm.Serialize key held across each password
// confirmation and the write that carries its token, so that writes in
// parallel never confirm in between.
const confirmLock = "password-confirmation"

// TypeScript is the type of a scheduled task that runs a user-defined
// script.
const TypeScript = "script"

// MaxScript is the longest script, in bytes, of a scheduled task. DSM stores
// scripts up to this length whole. It acknowledges a longer one and keeps the
// task without its script, or loses the task: with 8193 bytes in 8192
// characters it kept no script, so it counts bytes, though its UI counts
// characters. A triggered task has no such limit.
const MaxScript = 8192

// checkScript refuses a scheduled task's script longer than MaxScript before
// it is sent.
func checkScript(m client.Method, script string) error {
	if len(script) > MaxScript {
		return &client.RequestError{API: m.API, Method: m.Name, What: fmt.Sprintf("the script is %d bytes long; at most %d are written", len(script), MaxScript)}
	}

	return nil
}

// Listed is one task of SYNO.Core.TaskScheduler list: a task of any kind,
// scheduled or triggered. Fields DSM did not return are nil.
type Listed struct {
	// ID is DSM's id of the task; nil when DSM lists none.
	ID   *int64
	Name string
	// Type is the kind of task, such as "script", "event_script",
	// "recycle" or "beep".
	Type string
	// Owner is the account the task runs as.
	Owner *string
	// RealOwner is DSM's owner of the task record, which id-keyed writes
	// name: "root" for every task an administrator created. DSM leaves it
	// out of every task while any triggered task exists.
	RealOwner       *string
	Enabled         *bool
	NextTriggerTime *string
	Action          *string
	CanRun          *bool
	CanEdit         *bool
	CanDelete       *bool
}

// Triggered reports whether the task is triggered by an event, not a schedule.
func (l Listed) Triggered() bool {
	return strings.HasPrefix(l.Type, "event")
}

// List returns every task DSM lists in Task Scheduler, scheduled and
// triggered, sorted by type, name and id. Every task with an id is
// registered with the write guard under its name.
func List(ctx context.Context, c *client.Client) ([]Listed, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodScheduledList, client.Params{
		"offset":         0,
		"limit":          -1,
		"sort_by":        "next_trigger_time",
		"sort_direction": "asc",
	}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodScheduledList, data, "tasks")
	if err != nil {
		return nil, err
	}

	tasks := make([]Listed, 0, len(items))

	for _, o := range items {
		name, kind := o.String("name"), o.String("type")
		if name == nil || kind == nil {
			return nil, &client.UnexpectedReplyError{API: MethodScheduledList.API, Method: MethodScheduledList.Name, What: "a task lacks its name or type"}
		}

		t := Listed{
			ID:              o.Int("id"),
			Name:            *name,
			Type:            *kind,
			Owner:           o.String("owner"),
			RealOwner:       o.String("real_owner"),
			Enabled:         o.Bool("enable"),
			NextTriggerTime: o.String("next_trigger_time"),
			Action:          o.String("action"),
			CanRun:          o.Bool("can_run"),
			CanEdit:         o.Bool("can_edit"),
			CanDelete:       o.Bool("can_delete"),
		}

		// Triggered tasks are listed with ids DSM numbers anew on every
		// list; only scheduled tasks' ids name them.
		if t.ID != nil && !t.Triggered() {
			c.SeeID(scheduledAPI, strconv.FormatInt(*t.ID, 10), t.Name)
		}

		tasks = append(tasks, t)
	}

	slices.SortFunc(tasks, func(a, b Listed) int {
		if n := strings.Compare(a.Type, b.Type); n != 0 {
			return n
		}

		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}

		return cmpID(a.ID, b.ID)
	})

	return tasks, nil
}

func cmpID(a, b *int64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	case *a < *b:
		return -1
	case *a > *b:
		return 1
	}

	return 0
}

// FindScheduled returns the scheduled (not event-triggered) task with id, or
// found=false when the complete list does not contain it.
func FindScheduled(ctx context.Context, c *client.Client, id int64) (Listed, bool, error) {
	tasks, err := List(ctx, c)
	if err != nil {
		return Listed{}, false, err
	}

	for _, t := range tasks {
		if t.ID != nil && *t.ID == id && !t.Triggered() {
			return t, true, nil
		}
	}

	return Listed{}, false, nil
}

// RealOwnerOf is the real_owner id-keyed calls name for a listed task: the
// list's, or none when the list leaves it out. DSM's get and set ignore it,
// and delete and run accept it left out, but run refuses one that is not the
// list's.
func RealOwnerOf(l Listed) string {
	if l.RealOwner == nil {
		return ""
	}

	return *l.RealOwner
}

func withRealOwner(p client.Params, realOwner string) client.Params {
	if realOwner != "" {
		p["real_owner"] = realOwner
	}

	return p
}

// ScheduledNamed returns every scheduled task named exactly name. DSM does
// not keep names unique.
func ScheduledNamed(ctx context.Context, c *client.Client, name string) ([]Listed, error) {
	tasks, err := List(ctx, c)
	if err != nil {
		return nil, err
	}

	var out []Listed

	for _, t := range tasks {
		if t.Name == name && !t.Triggered() && t.ID != nil {
			out = append(out, t)
		}
	}

	return out, nil
}

// Scheduled is one scheduled task as get v4 answers it.
type Scheduled struct {
	ID      int64
	Name    string
	Type    string
	Owner   string
	Enabled bool
	// Schedule is nil when the task's schedule fits none of the shapes the
	// provider manages; ScheduleErr says why.
	Schedule    *Schedule
	ScheduleErr error
	// Script and the notification fields are those of a script task; nil
	// for other types.
	Script        *string
	Notify        *bool
	NotifyMail    *string
	NotifyOnError *bool
}

// GetScheduled reads the task id with get v4. realOwner is RealOwnerOf the
// task. DSM answers CodeScheduledNotFound for an id it
// does not have.
func GetScheduled(ctx context.Context, c *client.Client, id int64, realOwner string) (Scheduled, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodScheduledGet, withRealOwner(client.Params{"id": id}, realOwner), &data); err != nil {
		return Scheduled{}, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodScheduledGet.API, Method: MethodScheduledGet.Name, What: what}
	}

	gotID, name, kind, owner, enabled := data.Int("id"), data.String("name"), data.String("type"), data.String("owner"), data.Bool("enable")
	if gotID == nil || *gotID != id || name == nil || kind == nil || owner == nil || enabled == nil {
		return Scheduled{}, unexpected("the reply is not the task asked for, with its name, type, owner and enable")
	}

	c.SeeID(scheduledAPI, strconv.FormatInt(id, 10), *name)

	t := Scheduled{ID: id, Name: *name, Type: *kind, Owner: *owner, Enabled: *enabled}

	var schedule dsm.Object
	if raw, ok := data["schedule"]; !ok || json.Unmarshal(raw, &schedule) != nil || schedule == nil {
		return Scheduled{}, unexpected("the task has no schedule object")
	}

	s, err := DecodeSchedule(schedule)
	if err != nil {
		t.ScheduleErr = err
	} else {
		t.Schedule = &s
	}

	var extra dsm.Object
	if raw, ok := data["extra"]; ok && json.Unmarshal(raw, &extra) == nil && extra != nil {
		t.Script = extra.String("script")
		t.Notify = extra.Bool("notify_enable")
		t.NotifyMail = extra.String("notify_mail")
		t.NotifyOnError = extra.Bool("notify_if_error")
	}

	if t.Type == TypeScript && t.Script == nil {
		return Scheduled{}, unexpected("a script task has no script")
	}

	return t, nil
}

// ScheduledSpec is a scheduled script task as the provider writes it.
type ScheduledSpec struct {
	Name     string
	Owner    string
	Enabled  bool
	Schedule Schedule
	Script   string
	// Notify sends mail to NotifyMail after a run; with NotifyOnError only
	// after a run that failed.
	Notify        bool
	NotifyMail    []string
	NotifyOnError bool
}

func (s ScheduledSpec) params(m client.Method) (client.Params, error) {
	if err := checkScript(m, s.Script); err != nil {
		return nil, err
	}

	schedule, err := s.Schedule.Encode()
	if err != nil {
		return nil, &client.RequestError{API: m.API, Method: m.Name, What: err.Error()}
	}

	return client.Params{
		"name":     s.Name,
		"owner":    s.Owner,
		"enable":   s.Enabled,
		"schedule": schedule,
		"extra": map[string]any{
			"notify_enable":   s.Notify,
			"notify_mail":     strings.Join(s.NotifyMail, ","),
			"notify_if_error": s.NotifyOnError,
			"script":          s.Script,
		},
	}, nil
}

// CreateScheduled creates a script task and returns its id. A task owned by
// root goes through SYNO.Core.TaskScheduler.Root, after the password is
// confirmed again in the same session; the other owners through the plain
// API. real_owner is the signed-in account, as DSM's UI sends it.
func CreateScheduled(ctx context.Context, c *client.Client, spec ScheduledSpec) (int64, error) {
	m := MethodScheduledCreate
	if IsRoot(spec.Owner) {
		m = MethodScheduledRootCreate
	}

	p, err := spec.params(m)
	if err != nil {
		return 0, err
	}

	p["real_owner"] = c.Username()
	p["type"] = TypeScript

	var data dsm.Object
	if err := write(ctx, c, m, p, &data); err != nil {
		return 0, err
	}

	return createdID(m, data)
}

// SetScheduled writes the whole task id. The new owner decides the API, as
// in DSM's UI: root through .Root with a confirmation, any other owner
// through the plain API, also when the task was root's. realOwner is
// RealOwnerOf the task.
func SetScheduled(ctx context.Context, c *client.Client, id int64, realOwner string, spec ScheduledSpec) error {
	m := MethodScheduledSet
	if IsRoot(spec.Owner) {
		m = MethodScheduledRootSet
	}

	p, err := spec.params(m)
	if err != nil {
		return err
	}

	p["id"] = id
	withRealOwner(p, realOwner)

	// DSM answers {id}; the caller reads the task back anyway.
	return write(ctx, c, m, p, nil)
}

// write sends the create or set m of a scheduled or triggered task. One
// through a .Root API is confirmed first and carries the token.
func write(ctx context.Context, c *client.Client, m client.Method, p client.Params, out any) error {
	if m.API == scheduledRootAPI || m.API == eventRootAPI {
		defer dsm.Serialize(c, confirmLock)()

		token, err := confirm(ctx, c, m)
		if err != nil {
			return err
		}

		p[client.ConfirmParam] = token
	}

	return c.Call(ctx, m, p, out)
}

// createdID reads the id a create answers.
func createdID(m client.Method, data dsm.Object) (int64, error) {
	id := data.Int("id")
	if id == nil {
		return 0, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply has no task id"}
	}

	return *id, nil
}

// ConfirmError is a password confirmation DSM refused or did not answer: the
// write that needed it was not sent.
type ConfirmError struct {
	Err error
}

func (e *ConfirmError) Error() string {
	msg := "DSM did not confirm the provider's password, which a task owned by root needs, so the task was not written"
	if client.IsSafe(e.Err) {
		msg += ": " + e.Err.Error()
	}

	return msg
}

func (e *ConfirmError) Unwrap() error { return e.Err }

// SafeError marks the message as free of secrets.
func (e *ConfirmError) SafeError() {}

// confirm asks DSM for a confirmation token for the write m. Its failure is
// reported as a write that was never sent, whatever happened to the
// confirmation itself.
func confirm(ctx context.Context, c *client.Client, m client.Method) (client.Secret, error) {
	token, err := c.ConfirmPassword(ctx)
	if err != nil {
		return client.Secret{}, &client.NotSentError{API: m.API, Method: m.Name, Err: &ConfirmError{Err: err}}
	}

	return token, nil
}

// taskRef names a scheduled task in delete and run.
type taskRef struct {
	ID        int64  `json:"id"`
	RealOwner string `json:"real_owner,omitempty"`
}

// DeleteScheduled deletes the task id, root's too, through the plain API.
// DSM answers CodeScheduledDeleteFailed for an id it does not have.
func DeleteScheduled(ctx context.Context, c *client.Client, id int64, realOwner string) error {
	return c.Call(ctx, MethodScheduledDelete, client.Params{"tasks": []taskRef{{ID: id, RealOwner: realOwner}}}, nil)
}

// RunScheduled starts the task id now, in the background, also when it is
// disabled. DSM answers CodeScheduledRunFailed for an id it does not have.
func RunScheduled(ctx context.Context, c *client.Client, id int64, realOwner string) error {
	return c.Call(ctx, MethodScheduledRun, client.Params{"tasks": []taskRef{{ID: id, RealOwner: realOwner}}}, nil)
}

// Run is one run of a task from its history.
type Run struct {
	// ID tells runs of one task apart: a scheduled task's timestamp, a
	// triggered task's result id.
	ID string
	// ExitType is "running" while the script runs, then "normal" for exit
	// code 0, or another type such as "by_signal", which DSM also reports
	// for a script that exited with a non-zero code, "error" or "stop".
	ExitType string
	ExitCode int64
	Start    string
	Stop     string
}

// Running reports whether the run has not ended.
func (r Run) Running() bool {
	return r.ExitType == "running"
}

// Failed reports whether the run ended other than normally with code 0.
func (r Run) Failed() bool {
	return !r.Running() && (r.ExitType != "normal" || r.ExitCode != 0)
}

func (r Run) String() string {
	return fmt.Sprintf("started %s, ended %s, exit type %s, exit code %d", r.Start, r.Stop, r.ExitType, r.ExitCode)
}

// ScheduledRuns returns the task's runs, newest first. An id DSM does not
// have reads as no runs.
func ScheduledRuns(ctx context.Context, c *client.Client, id int64) ([]Run, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodScheduledHistory, client.Params{"id": id}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodScheduledHistory, data)
	if err != nil {
		return nil, err
	}

	runs := make([]Run, 0, len(items))

	for _, o := range items {
		ts, kind, code := o.String("timestamp"), o.String("exit_type"), o.Int("exit_code")
		if ts == nil || kind == nil || code == nil {
			return nil, &client.UnexpectedReplyError{API: MethodScheduledHistory.API, Method: MethodScheduledHistory.Name, What: "a run lacks its timestamp, exit_type or exit_code"}
		}

		runs = append(runs, Run{ID: *ts, ExitType: *kind, ExitCode: *code, Start: dsm.Deref(o.String("start_time")), Stop: dsm.Deref(o.String("stop_time"))})
	}

	return runs, nil
}

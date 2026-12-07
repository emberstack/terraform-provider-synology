package task

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Events are the events a triggered task can wait for, as DSM 7.4.1's
// event_list names them.
var Events = []string{"bootup", "shutdown"}

// OperationScript is the operation type of a triggered task that runs a
// user-defined script.
const OperationScript = "script"

// RootUID is the uid DSM keys root's ownership of a triggered task with.
const RootUID = "0"

// ScriptPercentProblem explains why a triggered task's script may not
// contain "%": DSM 7.4.1's EventScheduler create answers HTTP 502 for such a
// script, such as one with printf '%s', and stores nothing.
const ScriptPercentProblem = "the script contains %, which DSM's EventScheduler cannot store (it answers HTTP 502); " +
	"move the command into a script file and run that file instead"

// Triggered is one task SYNO.Core.EventScheduler list answers: a task run
// when DSM boots or shuts down.
type Triggered struct {
	Name string
	// OwnerUID and Owner are the uid and name of the account the script runs
	// as: the one key and value of DSM's owner object.
	OwnerUID string
	Owner    string
	Event    string
	// DependsOn are the tasks of the same event this one runs after.
	DependsOn     []string
	Enabled       bool
	OperationType string
	// Script is the operation: the script of a script task.
	Script        string
	Notify        *bool
	NotifyMail    *string
	NotifyOnError *bool
}

// Root reports whether the task runs as root: DSM keys root's ownership by
// uid RootUID, whatever name goes with it, and DSM's UI routes such a task
// through the .Root API.
func (t Triggered) Root() bool {
	return t.OwnerUID == RootUID || IsRoot(t.Owner)
}

// ListTriggered returns every triggered task. DSM's list is a bare array
// that holds each whole task, script included, and has no paging.
func ListTriggered(ctx context.Context, c *client.Client) ([]Triggered, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodEventList, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodEventList, data)
	if err != nil {
		return nil, err
	}

	tasks := make([]Triggered, 0, len(items))

	for _, o := range items {
		t, err := decodeTriggered(o)
		if err != nil {
			return nil, err
		}

		tasks = append(tasks, t)
	}

	return tasks, nil
}

// FindTriggered returns the triggered task named exactly name, or
// found=false when DSM's list does not contain it.
func FindTriggered(ctx context.Context, c *client.Client, name string) (Triggered, bool, error) {
	tasks, err := ListTriggered(ctx, c)
	if err != nil {
		return Triggered{}, false, err
	}

	for _, t := range tasks {
		if t.Name == name {
			return t, true, nil
		}
	}

	return Triggered{}, false, nil
}

// TriggeredNames returns the name of every triggered task.
func TriggeredNames(ctx context.Context, c *client.Client) ([]string, error) {
	tasks, err := ListTriggered(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(tasks))
	for _, t := range tasks {
		names = append(names, t.Name)
	}

	return names, nil
}

func decodeTriggered(o dsm.Object) (Triggered, error) {
	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodEventList.API, Method: MethodEventList.Name, What: what}
	}

	name, event, enabled, opType, op := o.String("task_name"), o.String("event"), o.Bool("enable"), o.String("operation_type"), o.String("operation")
	if name == nil || *name == "" || event == nil || enabled == nil || opType == nil || op == nil {
		return Triggered{}, unexpected("a task lacks its task_name, event, enable, operation_type or operation")
	}

	var owner map[string]string
	if raw, ok := o["owner"]; !ok || json.Unmarshal(raw, &owner) != nil || len(owner) != 1 {
		return Triggered{}, unexpected("a task's owner is not one uid and name")
	}

	t := Triggered{
		Name:          *name,
		Event:         *event,
		Enabled:       *enabled,
		OperationType: *opType,
		Script:        *op,
		DependsOn:     DecodeDepends(deref(o.String("depend_on_task"))),
		Notify:        o.Bool("notify_enable"),
		NotifyMail:    o.String("notify_mail"),
		NotifyOnError: o.Bool("notify_if_error"),
	}

	for uid, owner := range owner {
		t.OwnerUID, t.Owner = uid, owner
	}

	return t, nil
}

// EncodeDepends returns DSM's depend_on_task: each name in brackets, "[a][b]",
// or "" for none.
func EncodeDepends(names []string) string {
	var b strings.Builder

	for _, n := range names {
		b.WriteString("[" + n + "]")
	}

	return b.String()
}

// DecodeDepends reads DSM's depend_on_task.
func DecodeDepends(raw string) []string {
	if len(raw) < 2 || raw[0] != '[' || raw[len(raw)-1] != ']' {
		return nil
	}

	return strings.Split(raw[1:len(raw)-1], "][")
}

// TriggeredSpec is a triggered script task as the provider writes it.
type TriggeredSpec struct {
	Name string
	// Owner is the account the script runs as, and OwnerUID its uid; root's
	// is RootUID.
	Owner         string
	OwnerUID      int64
	Event         string
	DependsOn     []string
	Enabled       bool
	Script        string
	Notify        bool
	NotifyMail    []string
	NotifyOnError bool
}

// UID is the uid the task's owner is written with: RootUID for root.
func (s TriggeredSpec) UID() string {
	if IsRoot(s.Owner) {
		return RootUID
	}

	return strconv.FormatInt(s.OwnerUID, 10)
}

func (s TriggeredSpec) params(m client.Method) (client.Params, error) {
	if err := checkScript(m, s.Script); err != nil {
		return nil, err
	}

	if strings.Contains(s.Script, "%") {
		return nil, &client.RequestError{API: m.API, Method: m.Name, What: ScriptPercentProblem}
	}

	uid := s.UID()

	return client.Params{
		"task_name":       s.Name,
		"owner":           map[string]string{uid: s.Owner},
		"event":           s.Event,
		"depend_on_task":  EncodeDepends(s.DependsOn),
		"enable":          s.Enabled,
		"notify_enable":   s.Notify,
		"notify_mail":     strings.Join(s.NotifyMail, ","),
		"notify_if_error": s.NotifyOnError,
		"operation_type":  OperationScript,
		"operation":       s.Script,
	}, nil
}

// CreateTriggered creates a triggered script task. DSM answers success
// without data, or CodeEventFailed with errors "DUPLICATE_PRIMARY_KEY" for a
// name that is taken. A task owned by root goes through .Root after a
// password confirmation.
func CreateTriggered(ctx context.Context, c *client.Client, spec TriggeredSpec) error {
	m := MethodEventCreate
	if IsRoot(spec.Owner) {
		m = MethodEventRootCreate
	}

	p, err := spec.params(m)
	if err != nil {
		return err
	}

	return writeTriggered(ctx, c, m, p)
}

// SetTriggered writes the whole task. The new owner decides the API, as for
// create. DSM answers success for a name it does not have, and changes
// nothing; the event of a task can change, though DSM's UI does not offer it.
func SetTriggered(ctx context.Context, c *client.Client, spec TriggeredSpec) error {
	m := MethodEventSet
	if IsRoot(spec.Owner) {
		m = MethodEventRootSet
	}

	p, err := spec.params(m)
	if err != nil {
		return err
	}

	return writeTriggered(ctx, c, m, p)
}

func writeTriggered(ctx context.Context, c *client.Client, m client.Method, p client.Params) error {
	if m.API == eventRootAPI {
		defer dsm.Serialize(c, confirmLock)()

		token, err := confirm(ctx, c, m)
		if err != nil {
			return err
		}

		p[client.ConfirmParam] = token
	}

	return c.Call(ctx, m, p, nil)
}

// DeleteTriggered deletes the task name. DSM answers success also for a name
// it does not have, and removes the task from the depend_on_task of tasks
// that depended on it.
func DeleteTriggered(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodEventDelete, client.Params{"task_name": name}, nil)
}

// RunTriggered runs the task's script now, in the background, also when it
// is disabled; it does not fire the event. DSM answers success also for a
// name it does not have.
func RunTriggered(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodEventRun, client.Params{"task_name": name}, nil)
}

// TriggeredResults returns the task's runs, oldest first. A task that never
// ran, or does not exist, answers success without data, which reads as none.
func TriggeredResults(ctx context.Context, c *client.Client, name string) ([]Run, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodEventResults, client.Params{"task_name": name}, &data); err != nil {
		return nil, err
	}

	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}

	items, err := dsm.DecodeArray(MethodEventResults, data)
	if err != nil {
		return nil, err
	}

	runs := make([]Run, 0, len(items))

	for _, o := range items {
		id := o.Int("result_id")

		var exit dsm.Object
		if raw, ok := o["exit_info"]; ok {
			_ = json.Unmarshal(raw, &exit)
		}

		if id == nil {
			return nil, &client.UnexpectedReplyError{API: MethodEventResults.API, Method: MethodEventResults.Name, What: "a result lacks its result_id"}
		}

		run := Run{ID: strconv.FormatInt(*id, 10), Start: deref(o.String("start_time")), Stop: deref(o.String("stop_time")), ExitType: "running"}

		// A run that has not ended has no exit type yet.
		if kind, code := exit.String("exit_type"), exit.Int("exit_code"); kind != nil && code != nil {
			run.ExitType, run.ExitCode = *kind, *code
		}

		runs = append(runs, run)
	}

	return runs, nil
}

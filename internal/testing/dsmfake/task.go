package dsmfake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Task Scheduler: scheduled tasks (SYNO.Core.TaskScheduler) keyed by id, and
// tasks triggered by boot or shutdown (SYNO.Core.EventScheduler) keyed by
// name, with their .Root twins, which need a password confirmation.
//
// As on DSM 7.4.1: ids are reused, lowest free first; names of scheduled
// tasks need not be unique; get and set ignore real_owner, run refuses one
// other than the list's; list leaves real_owner out of every task while a
// triggered task exists, and lists triggered tasks with ids numbered from
// 1000 in list order. Event writes of a missing name answer success and do
// nothing. A run ends at once with exit code N for a script "exit N" (and
// exit type by_signal for N other than 0), or 0; a script starting with
// "sleep" shows as running on the first history read after the run.
//
// Stricter or looser than DSM is known to be: owner names match exactly (what
// DSM answers to root in another case was never recorded); a triggered script
// with a %, which DSM answers with HTTP 502, and a script of any length, which
// DSM may lose, are stored. Never recorded on DSM, and here only for tests to
// seed: a triggered task of another operation type (SetTriggeredOperation), a
// set that keeps the old owner's uid (KeepTriggeredOwnerUID), and an owner
// whose uid and name do not belong together (SetTriggeredOwner). The faults of
// taskFaults stand for a DSM that is busy or late; they are not recordings.
//
// A monthly schedule that names no week is answered in a plain set only: a
// create or a .Root write that sends one fails the test, as no recording of
// DSM's answer to it is pinned.

// Codes DSM answers the Task Scheduler APIs with.
const (
	codeTaskFailed        = 4800
	codeTaskNotFound      = 4801
	codeTaskDeleteFailed  = 4802
	codeTaskRunFailed     = 4803
	codeTaskNotConfirmed  = 152
	codeEventFailed       = 117
	firstTriggeredTaskID  = 1000
	fakeTaskDate          = "2026/1/1"
	fakeTaskNextTrigger   = "2026-01-05 03:00"
	fakeEventFireTime     = "2026-01-01 00:00:00"
	fakeTaskRunStartEpoch = 1767225600
)

var exitScript = regexp.MustCompile(`^exit (\d+)$`)

type fakeScheduledTask struct {
	id       int64
	name     string
	owner    string
	enable   bool
	schedule map[string]any
	extra    map[string]any
	runs     []map[string]any
	pending  int
}

type fakeTriggeredTask struct {
	name     string
	owner    map[string]string
	event    string
	depend   string
	enable   bool
	notify   bool
	mail     string
	ifError  bool
	opType   string
	op       string
	results  []map[string]any
	lastExit map[string]any
}

type taskState struct {
	scheduled map[int64]*fakeScheduledTask
	triggered []*fakeTriggeredTask
	runs      int
	faults    taskFaults
}

// taskFaults are misbehaviours of Task Scheduler reads a test arms for the
// reads after the next task write: armed, they start with that write and
// last until ClearTaskFaults.
type taskFaults struct {
	busyArmed, busy               bool
	staleEnableArmed, staleEnable bool
	// busySkip is how many reads still answer before busy ones do.
	busySkip int
	// keepOwnerUID makes a set of a triggered task keep the uid the task
	// had, with the owner name sent.
	keepOwnerUID bool
}

// busyRead reports whether a read answers busy, counting the reads that
// answer before. Callers hold f.mu.
func (s *taskState) busyRead() bool {
	if !s.faults.busy {
		return false
	}

	if s.faults.busySkip > 0 {
		s.faults.busySkip--
		return false
	}

	return true
}

// wrote starts the armed faults. Callers hold f.mu.
func (s *taskState) wrote() {
	s.faults.busy = s.faults.busy || s.faults.busyArmed
	s.faults.staleEnable = s.faults.staleEnable || s.faults.staleEnableArmed
}

func init() {
	register(map[string]API{
		"SYNO.Core.TaskScheduler":       {Path: "entry.cgi", MinVersion: 1, MaxVersion: 4, RequestFormat: "JSON"},
		"SYNO.Core.TaskScheduler.Root":  {Path: "entry.cgi", MinVersion: 1, MaxVersion: 4, RequestFormat: "JSON"},
		"SYNO.Core.EventScheduler":      {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.EventScheduler.Root": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)

		switch api {
		case "SYNO.Core.TaskScheduler", "SYNO.Core.TaskScheduler.Root":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.scheduledTask(w, api != "SYNO.Core.TaskScheduler", method, form)
		case "SYNO.Core.EventScheduler", "SYNO.Core.EventScheduler.Root":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.triggeredTask(w, api != "SYNO.Core.EventScheduler", method, form)
		default:
			return false
		}

		return true
	})
}

// tasks returns the Task Scheduler state. Callers hold f.mu.
func (f *Fake) tasks() *taskState {
	return familyState(f, "task", func() *taskState {
		return &taskState{scheduled: map[int64]*fakeScheduledTask{}}
	})
}

// replyFailErrors answers a failure whose error carries errors, as DSM's task
// APIs do: a string or an object.
func replyFailErrors(w http.ResponseWriter, code int, errors any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"code": code, "errors": errors}})
}

// knownOwner reports whether DSM would accept name as a task owner: root or
// a local user, the signed-in account included. Callers hold f.mu.
func (f *Fake) knownOwner(name string) bool {
	if name == "root" || name == f.Username {
		return true
	}

	for _, u := range f.Users {
		if u["name"] == name {
			return true
		}
	}

	return false
}

// scheduledTask serves SYNO.Core.TaskScheduler and its .Root twin. Callers
// hold f.mu.
func (f *Fake) scheduledTask(w http.ResponseWriter, root bool, method string, form url.Values) {
	s := f.tasks()

	if root && method != "create" && method != "set" {
		replyFail(w, 103)
		return
	}

	if (method == "list" || method == "get") && s.busyRead() {
		replyFault(w, codeEventFailed)
		return
	}

	switch method {
	case "list":
		f.listScheduledTasks(w, s, form)
	case "get":
		id, ok := jsonValue[int64](form, "id")
		if !ok {
			replyFail(w, codeTaskFailed)
			return
		}

		t := s.scheduled[id]
		if t == nil {
			replyFail(w, codeTaskNotFound)
			return
		}

		reply := f.scheduledTaskReply(t)
		if owner, ok := jsonValue[string](form, "real_owner"); ok {
			reply["real_owner"] = owner
		}

		if s.faults.staleEnable {
			reply["enable"] = !t.enable
		}

		replyOK(w, reply)
	case "create", "set":
		f.writeScheduledTask(w, s, root, method, form)
	case "delete", "run":
		var refs []struct {
			ID        *int64  `json:"id"`
			RealOwner *string `json:"real_owner"`
		}

		if raw := form.Get("tasks"); json.Unmarshal([]byte(raw), &refs) != nil || len(refs) == 0 {
			replyFail(w, codeTaskFailed)
			return
		}

		for _, ref := range refs {
			t := (*fakeScheduledTask)(nil)
			if ref.ID != nil {
				t = s.scheduled[*ref.ID]
			}

			switch {
			case t == nil && method == "delete":
				replyFailErrors(w, codeTaskDeleteFailed, map[string]any{"msg": "Failed to delete task"})
				return
			case t == nil, method == "run" && ref.RealOwner != nil && *ref.RealOwner != "root":
				replyFailErrors(w, codeTaskRunFailed, map[string]any{"msg": "Failed to run task"})
				return
			}
		}

		for _, ref := range refs {
			if method == "delete" {
				delete(s.scheduled, *ref.ID)
				continue
			}

			f.runScheduledTask(s, s.scheduled[*ref.ID])
		}

		replyOK(w, nil)
	case "get_history_status_list":
		id, _ := jsonValue[int64](form, "id")

		runs := []map[string]any{}

		if t := s.scheduled[id]; t != nil {
			if t.pending > 0 {
				t.pending--
			} else {
				for _, r := range t.runs {
					finishRun(r)
				}
			}

			for i := len(t.runs) - 1; i >= 0; i-- {
				run := copyMap(t.runs[i])
				delete(run, "script")
				runs = append(runs, run)
			}
		}

		replyOK(w, runs)
	default:
		replyFail(w, 103)
	}
}

func (f *Fake) listScheduledTasks(w http.ResponseWriter, s *taskState, form url.Values) {
	ids := make([]int64, 0, len(s.scheduled))
	for id := range s.scheduled {
		ids = append(ids, id)
	}

	slices.Sort(ids)

	all := make([]map[string]any, 0, len(ids)+len(s.triggered))

	for _, id := range ids {
		t := s.scheduled[id]
		item := map[string]any{
			"action":            "Run: " + firstLine(fmt.Sprint(t.extra["script"])),
			"can_delete":        true,
			"can_edit":          true,
			"can_run":           true,
			"enable":            t.enable != s.faults.staleEnable,
			"id":                t.id,
			"name":              t.name,
			"next_trigger_time": fakeTaskNextTrigger,
			"owner":             t.owner,
			"type":              "script",
		}

		if len(s.triggered) == 0 {
			item["real_owner"] = "root"
		}

		all = append(all, item)
	}

	for i, t := range s.triggered {
		owner := ""
		for _, name := range t.owner {
			owner = name
		}

		all = append(all, map[string]any{
			"action":            "User-defined script",
			"can_delete":        true,
			"can_edit":          true,
			"can_run":           true,
			"enable":            t.enable != s.faults.staleEnable,
			"id":                firstTriggeredTaskID + i,
			"name":              t.name,
			"next_trigger_time": t.event,
			"owner":             owner,
			"type":              "event_script",
		})
	}

	offset, _ := jsonValue[int](form, "offset")
	limit, ok := jsonValue[int](form, "limit")

	if !ok || limit < 0 {
		limit = len(all)
	}

	page := all[min(offset, len(all)):min(offset+limit, len(all))]

	replyOK(w, map[string]any{"tasks": page, "total": len(all)})
}

// scheduledTaskReply is a task as get v4 answers it. DSM keeps a date on
// days of the week, and every day as week_day on a date.
func (f *Fake) scheduledTaskReply(t *fakeScheduledTask) map[string]any {
	schedule := copyMap(t.schedule)
	schedule["version"] = 4

	if _, ok := schedule["date"]; !ok {
		schedule["date"] = fakeTaskDate
	}

	if schedule["date_type"] == float64(1) || schedule["repeat_date"] == float64(1001) {
		schedule["week_day"] = "0,1,2,3,4,5,6"
	}

	if schedule["week_day"] == "" {
		schedule["week_day"] = "0"
	}

	return map[string]any{
		"action":         "Run: " + firstLine(fmt.Sprint(t.extra["script"])),
		"can_edit_name":  true,
		"can_edit_owner": true,
		"enable":         t.enable,
		"extra":          copyMap(t.extra),
		"id":             t.id,
		"name":           t.name,
		"owner":          t.owner,
		"schedule":       schedule,
		"type":           "script",
	}
}

func (f *Fake) writeScheduledTask(w http.ResponseWriter, s *taskState, root bool, method string, form url.Values) {
	name, okName := jsonValue[string](form, "name")
	owner, okOwner := jsonValue[string](form, "owner")
	enable, okEnable := jsonValue[bool](form, "enable")
	schedule, okSchedule := jsonValue[map[string]any](form, "schedule")
	extra, okExtra := jsonValue[map[string]any](form, "extra")

	// DSM refuses a monthly schedule that names no week.
	if weeks, _ := schedule["monthly_week"].([]any); schedule["repeat_date"] == float64(1003) && len(weeks) == 0 {
		if root || method != "set" {
			api := "SYNO.Core.TaskScheduler"
			if root {
				api += ".Root"
			}

			f.t.Errorf("dsmfake: %s.%s of a monthly schedule without a week; no recording of DSM's answer to that is pinned", api, method)
			replyFail(w, 101)

			return
		}

		replyFail(w, codeEventFailed)
		return
	}

	if !okName || !okOwner || !okEnable || !okSchedule || !okExtra {
		replyFail(w, codeTaskFailed)
		return
	}

	if method == "create" {
		if kind, _ := jsonValue[string](form, "type"); kind != "script" {
			replyFail(w, codeTaskFailed)
			return
		}
	}

	switch {
	case root && !f.useConfirmation(form.Get("_sid"), form.Get(ConfirmParam)):
		replyFail(w, codeTaskNotConfirmed)
		return
	case !root && owner == "root":
		replyFailErrors(w, codeTaskFailed, "Root need run on SYNO.Core.TaskScheduler.Root.")
		return
	case !f.knownOwner(owner):
		replyFailErrors(w, codeTaskFailed, "Invalid owner ["+owner+"]")
		return
	}

	t := &fakeScheduledTask{}

	if method == "set" {
		id, ok := jsonValue[int64](form, "id")
		if !ok || s.scheduled[id] == nil {
			replyFail(w, codeTaskNotFound)
			return
		}

		t = s.scheduled[id]
	} else {
		t.id = 1
		for s.scheduled[t.id] != nil {
			t.id++
		}

		s.scheduled[t.id] = t
	}

	// DSM raises the last hour of a repeat to the first hour.
	repeats := schedule["repeat_min"] != float64(0) || schedule["repeat_hour"] != float64(0)
	hour, okHour := schedule["hour"].(float64)

	if last, okLast := schedule["last_work_hour"].(float64); repeats && okHour && okLast && last < hour {
		schedule["last_work_hour"] = hour
	}

	t.name, t.owner, t.enable, t.schedule, t.extra = name, owner, enable, schedule, extra
	s.wrote()

	replyOK(w, map[string]any{"id": t.id})
}

func (f *Fake) runScheduledTask(s *taskState, t *fakeScheduledTask) {
	s.runs++
	start := fmt.Sprintf("2026-01-01 00:%02d:%02d", s.runs/60%60, s.runs%60)
	run := map[string]any{
		"exit_code":  0,
		"exit_type":  "normal",
		"start_time": start,
		"stop_time":  start,
		"timestamp":  strconv.Itoa(fakeTaskRunStartEpoch + s.runs),
		"script":     fmt.Sprint(t.extra["script"]),
	}

	if strings.HasPrefix(fmt.Sprint(t.extra["script"]), "sleep") {
		run["exit_type"], run["stop_time"] = "running", ""
		t.pending = 1
	}

	t.runs = append(t.runs, run)
	finishPendingless(run)
}

// finishPendingless ends a run at once unless it is one that sleeps.
func finishPendingless(run map[string]any) {
	if run["exit_type"] != "running" {
		finishRun(run)
	}
}

// finishRun sets a run's exit from its script, and drops the script, which
// DSM does not report.
func finishRun(run map[string]any) {
	script, ok := run["script"].(string)
	if !ok {
		return
	}

	delete(run, "script")

	code := 0
	if m := exitScript.FindStringSubmatch(strings.TrimSpace(script)); m != nil {
		code, _ = strconv.Atoi(m[1])
	}

	run["exit_code"], run["exit_type"], run["stop_time"] = code, "normal", run["start_time"]
	if code != 0 {
		run["exit_type"] = "by_signal"
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}

// triggeredTask serves SYNO.Core.EventScheduler and its .Root twin. Callers
// hold f.mu.
func (f *Fake) triggeredTask(w http.ResponseWriter, root bool, method string, form url.Values) {
	s := f.tasks()

	if root && method != "create" && method != "set" {
		replyFail(w, 103)
		return
	}

	find := func(name string) (int, *fakeTriggeredTask) {
		for i, t := range s.triggered {
			if t.name == name {
				return i, t
			}
		}

		return -1, nil
	}

	if method == "list" {
		if s.busyRead() {
			replyFault(w, codeEventFailed)
			return
		}

		items := make([]map[string]any, 0, len(s.triggered))
		for _, t := range s.triggered {
			item := triggeredTaskReply(t)
			if s.faults.staleEnable {
				item["enable"] = !t.enable
			}

			items = append(items, item)
		}

		replyOK(w, items)

		return
	}

	name, ok := jsonValue[string](form, "task_name")
	if !ok {
		replyFail(w, codeEventFailed)
		return
	}

	i, t := find(name)

	switch method {
	case "create", "set":
		f.writeTriggeredTask(w, s, root, method, t, form)
	case "delete":
		if t != nil {
			s.triggered = slices.Delete(s.triggered, i, i+1)

			for _, other := range s.triggered {
				deps := decodeDepends(other.depend)
				deps = slices.DeleteFunc(deps, func(d string) bool { return d == name })
				other.depend = encodeDepends(deps)
			}
		}

		replyOK(w, nil)
	case "run":
		if t != nil {
			s.runs++
			start := fmt.Sprintf("2026-01-01 00:%02d:%02d", s.runs/60%60, s.runs%60)
			code := 0

			if m := exitScript.FindStringSubmatch(strings.TrimSpace(t.op)); m != nil {
				code, _ = strconv.Atoi(m[1])
			}

			exit := map[string]any{"exit_code": code, "exit_type": "normal"}
			if code != 0 {
				exit["exit_type"] = "by_signal"
			}

			t.lastExit = exit
			t.results = append(t.results, map[string]any{
				"event_fire_time": start,
				"exit_info":       exit,
				"extra":           map[string]any{},
				"pid":             3000 + s.runs,
				"result_id":       len(t.results) + 1,
				"run_time_env":    map[string]any{},
				"start_time":      start,
				"stop_time":       start,
				"task_name":       t.name,
				"trigger_event":   "on_demand",
			})
		}

		replyOK(w, nil)
	case "result_list":
		if t == nil || len(t.results) == 0 {
			replyOK(w, nil)
			return
		}

		replyOK(w, t.results)
	default:
		replyFail(w, 103)
	}
}

func triggeredTaskReply(t *fakeTriggeredTask) map[string]any {
	reply := map[string]any{
		"depend_on_task":    t.depend,
		"description":       "",
		"enable":            t.enable,
		"event":             t.event,
		"extra":             map[string]any{},
		"last_exit_info":    map[string]any{},
		"notify_enable":     t.notify,
		"notify_if_error":   t.ifError,
		"notify_mail":       t.mail,
		"operation":         t.op,
		"operation_type":    t.opType,
		"owner":             t.owner,
		"run_the_same_time": false,
		"status":            map[string]any{},
		"task_name":         t.name,
	}

	if t.lastExit != nil {
		reply["last_exit_info"] = t.lastExit
		reply["last_start_time"] = fakeEventFireTime
		reply["last_stop_time"] = fakeEventFireTime
		reply["status"] = map[string]any{"running": []any{}}
	}

	return reply
}

func (f *Fake) writeTriggeredTask(w http.ResponseWriter, s *taskState, root bool, method string, t *fakeTriggeredTask, form url.Values) {
	name, _ := jsonValue[string](form, "task_name")
	owner, okOwner := jsonValue[map[string]string](form, "owner")
	event, okEvent := jsonValue[string](form, "event")
	depend, okDepend := form["depend_on_task"]
	enable, okEnable := jsonValue[bool](form, "enable")
	notify, _ := jsonValue[bool](form, "notify_enable")
	mail, _ := jsonValue[string](form, "notify_mail")
	ifError, _ := jsonValue[bool](form, "notify_if_error")
	opType, okType := jsonValue[string](form, "operation_type")
	op, okOp := jsonValue[string](form, "operation")

	if !okOwner || len(owner) != 1 || !okEvent || !okDepend || !okEnable || !okType || !okOp {
		replyFail(w, codeEventFailed)
		return
	}

	_, rootOwner := owner["0"]

	switch {
	case root && !f.useConfirmation(form.Get("_sid"), form.Get(ConfirmParam)):
		replyFail(w, codeTaskNotConfirmed)
		return
	case !root && rootOwner:
		replyFail(w, codeEventFailed)
		return
	case method == "create" && t != nil:
		replyFailErrors(w, codeEventFailed, "DUPLICATE_PRIMARY_KEY")
		return
	case method == "set" && t == nil:
		// DSM answers success and creates nothing.
		replyOK(w, nil)
		return
	case method == "create":
		t = &fakeTriggeredTask{name: name}
		s.triggered = append(s.triggered, t)
	}

	var deps string
	_ = json.Unmarshal([]byte(depend[0]), &deps)

	// Both maps hold one owner: the task's uid takes the name sent.
	if s.faults.keepOwnerUID && method == "set" {
		kept := map[string]string{}

		for uid := range t.owner {
			for _, sent := range owner {
				kept[uid] = sent
			}
		}

		owner = kept
	}

	t.owner, t.event, t.depend, t.enable = owner, event, deps, enable
	t.notify, t.mail, t.ifError, t.opType, t.op = notify, mail, ifError, opType, op
	s.wrote()

	replyOK(w, nil)
}

func decodeDepends(raw string) []string {
	if len(raw) < 2 {
		return nil
	}

	return strings.Split(raw[1:len(raw)-1], "][")
}

func encodeDepends(names []string) string {
	if len(names) == 0 {
		return ""
	}

	return "[" + strings.Join(names, "][") + "]"
}

// AddScheduledTask adds a scheduled script task as if made in DSM: weekly on
// Monday at 03:00, disabled. It returns its id.
func (f *Fake) AddScheduledTask(name, owner, script string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.tasks()

	t := &fakeScheduledTask{id: 1, name: name, owner: owner, extra: map[string]any{
		"notify_enable": false, "notify_if_error": false, "notify_mail": "", "script": script,
	}, schedule: map[string]any{
		"date_type": float64(0), "repeat_date": float64(1002), "week_day": "1", "monthly_week": []any{}, "hour": float64(3),
		"minute": float64(0), "repeat_min": float64(0), "repeat_hour": float64(0), "last_work_hour": float64(3),
		"repeat_min_store_config": []any{}, "repeat_hour_store_config": []any{},
	}}

	for s.scheduled[t.id] != nil {
		t.id++
	}

	s.scheduled[t.id] = t

	return t.id
}

// ScheduledTask returns the scheduled task id as get v4 answers it, or nil.
func (f *Fake) ScheduledTask(id int64) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	t := f.tasks().scheduled[id]
	if t == nil {
		return nil
	}

	return f.scheduledTaskReply(t)
}

// ScheduledTaskIDs returns the ids of the scheduled tasks named name.
func (f *Fake) ScheduledTaskIDs(name string) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []int64

	for id, t := range f.tasks().scheduled {
		if t.name == name {
			ids = append(ids, id)
		}
	}

	slices.Sort(ids)

	return ids
}

// RenameScheduledTask renames the task id, as someone in DSM would.
func (f *Fake) RenameScheduledTask(id int64, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.tasks().scheduled[id]; t != nil {
		t.name = name
	}
}

// SetScheduledScript changes the task's script, as someone in DSM would.
func (f *Fake) SetScheduledScript(id int64, script string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.tasks().scheduled[id]; t != nil {
		t.extra["script"] = script
	}
}

// SetScheduledOwner changes the task's owner, as someone in DSM would.
func (f *Fake) SetScheduledOwner(id int64, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.tasks().scheduled[id]; t != nil {
		t.owner = owner
	}
}

// SetScheduledSchedule changes keys of the task's schedule as DSM stores
// them, such as values DSM's UI never writes.
func (f *Fake) SetScheduledSchedule(id int64, changes map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.tasks().scheduled[id]; t != nil {
		for k, v := range changes {
			t.schedule[k] = v
		}
	}
}

// RemoveScheduledTask deletes the task id, as someone in DSM would.
func (f *Fake) RemoveScheduledTask(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.tasks().scheduled, id)
}

// ScheduledTaskRuns counts the runs of the task id.
func (f *Fake) ScheduledTaskRuns(id int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.tasks().scheduled[id]; t != nil {
		return len(t.runs)
	}

	return 0
}

// AddTriggeredTask adds a disabled boot-up task as if made in DSM.
func (f *Fake) AddTriggeredTask(name, owner, uid, script string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.tasks()
	s.triggered = append(s.triggered, &fakeTriggeredTask{
		name: name, owner: map[string]string{uid: owner}, event: "bootup", opType: "script", op: script,
	})
}

// TriggeredTask returns the triggered task name as list answers it, or nil.
func (f *Fake) TriggeredTask(name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.tasks().triggered {
		if t.name == name {
			return triggeredTaskReply(t)
		}
	}

	return nil
}

// SetTriggeredScript changes a triggered task's script, as someone in DSM
// would.
func (f *Fake) SetTriggeredScript(name, script string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.tasks().triggered {
		if t.name == name {
			t.op = script
		}
	}
}

// SetTriggeredOwner sets a triggered task's owner as DSM stores it, a uid
// and a name, which DSM takes from a write as they are sent.
func (f *Fake) SetTriggeredOwner(name, uid, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.tasks().triggered {
		if t.name == name {
			t.owner = map[string]string{uid: owner}
		}
	}
}

// SetTriggeredDepends makes a triggered task depend on others, as someone in
// DSM would.
func (f *Fake) SetTriggeredDepends(name string, depends ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.tasks().triggered {
		if t.name == name {
			t.depend = encodeDepends(depends)
		}
	}
}

// RemoveTriggeredTask deletes a triggered task, as someone in DSM would.
func (f *Fake) RemoveTriggeredTask(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.tasks()
	s.triggered = slices.DeleteFunc(s.triggered, func(t *fakeTriggeredTask) bool { return t.name == name })
}

// TriggeredTaskRuns counts the runs of a triggered task.
func (f *Fake) TriggeredTaskRuns(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.tasks().triggered {
		if t.name == name {
			return len(t.results)
		}
	}

	return 0
}

// BusyTaskReadsAfterWrite makes Task Scheduler list and get answer 117, busy,
// from the next task write on until ClearTaskFaults, after the first skip of
// them answer, as when DSM acts on a write and then stops answering.
func (f *Fake) BusyTaskReadsAfterWrite(skip int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.tasks()
	s.faults.busyArmed, s.faults.busySkip = true, skip
}

// StaleEnableAfterWrite makes Task Scheduler reads show every task's enable
// negated from the next task write on until ClearTaskFaults, as when DSM
// stores a write but shows one of its settings differently.
func (f *Fake) StaleEnableAfterWrite() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tasks().faults.staleEnableArmed = true
}

// KeepTriggeredOwnerUID makes every set of a triggered task, until
// ClearTaskFaults, store the owner name sent under the uid the task had, so
// DSM shows the new owner's name with the old owner's uid.
func (f *Fake) KeepTriggeredOwnerUID() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tasks().faults.keepOwnerUID = true
}

// ClearTaskFaults ends the faults BusyTaskReadsAfterWrite,
// StaleEnableAfterWrite and KeepTriggeredOwnerUID armed.
func (f *Fake) ClearTaskFaults() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tasks().faults = taskFaults{}
}

// SetTriggeredOperation changes a triggered task's operation type and
// operation, as a task DSM made for another purpose would show them.
func (f *Fake) SetTriggeredOperation(name, opType, op string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range f.tasks().triggered {
		if t.name == name {
			t.opType, t.op = opType, op
		}
	}
}

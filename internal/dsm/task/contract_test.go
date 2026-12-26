package task_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// weekly is the schedule a contract task starts with: Monday and Friday at
// 03:00.
var weekly = task.Schedule{Frequency: task.FrequencyWeekly, DaysOfWeek: []string{"monday", "friday"}, DateRepeat: "none", Hour: 3}

// fidelity is a script with the characters a store could alter. It only
// echoes.
const fidelity = "echo \"a b\" 'c' $HOME \\\\ café ✓\r\nprintf '%s\\n' x\n\n"

// contract is how Task Scheduler answers the calls the provider makes,
// including the refusals it relies on. Every task is a tfacc- task, created
// disabled, whose script exits at once; triggered tasks run on boot only,
// and the scenario never fires their event.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	me := c.Username()
	name := func(suffix string) string { return dsmtest.Prefix + token + "-" + suffix }

	scheduledContract(ctx, t, c, me, name)
	triggeredContract(ctx, t, c, me, name)
}

func scheduledContract(ctx context.Context, t *testing.T, c *client.Client, me string, name func(string) string) {
	t.Helper()

	spec := task.ScheduledSpec{Name: name("a"), Owner: me, Schedule: weekly, Script: "true"}

	id, err := task.CreateScheduled(ctx, c, spec)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	l, found, err := task.FindScheduled(ctx, c, id)
	if err != nil || !found || l.Name != spec.Name || l.Type != task.TypeScript || dsmtest.Str(l.Owner) != me || dsmtest.True(l.Enabled) {
		t.Fatalf("find after create = %+v, %v, %v", l, found, err)
	}

	got := get(ctx, t, c, l)
	if !matches(got, spec) {
		t.Errorf("get after create = %+v", got)
	}

	// DSM keeps names unique for nobody: a second task of the same name gets
	// its own id.
	dup, err := task.CreateScheduled(ctx, c, spec)
	if err != nil || dup == id {
		t.Errorf("a create with a taken name = %d, %v; want another id", dup, err)
	}

	if named, err := task.ScheduledNamed(ctx, c, spec.Name); err != nil || len(named) != 2 {
		t.Errorf("tasks named %s = %d, %v; want 2", spec.Name, len(named), err)
	}

	if err := task.DeleteScheduled(ctx, c, dup, ""); err != nil {
		t.Errorf("delete without real_owner: %v", err)
	}

	// Every shape of schedule the provider writes reads back as written.
	for _, s := range []task.Schedule{
		{Frequency: task.FrequencyDaily, DateRepeat: "none", Hour: 4, Minute: 30},
		{Frequency: task.FrequencyMonthly, DaysOfWeek: []string{"sunday"}, WeeksOfMonth: []string{"first", "last"}, DateRepeat: "none", Hour: 2, Minute: 15},
		{Frequency: task.FrequencyDate, Date: "2027-01-15", DateRepeat: "none", Hour: 5, Minute: 45},
		{Frequency: task.FrequencyDate, Date: "2027-03-01", DateRepeat: "yearly", Hour: 5},
		{Frequency: task.FrequencyDaily, DateRepeat: "none", RepeatMinutes: 5, RepeatUntilHour: 23},
		// Numbers DSM's UI never offers: hour 24, a 7-minute repeat, both
		// repeats, and a last hour off the repeat grid.
		{Frequency: task.FrequencyDaily, DateRepeat: "none", Hour: 24, RepeatMinutes: 7, RepeatHours: 2, RepeatUntilHour: 24},
		{Frequency: task.FrequencyDaily, DateRepeat: "none", Hour: 1, RepeatHours: 2, RepeatUntilHour: 20},
		{Frequency: task.FrequencyDaily, DateRepeat: "none", Hour: 1, RepeatHours: 2, RepeatUntilHour: 21},
	} {
		spec.Schedule = s
		set(ctx, t, c, id, spec)
	}

	refusedSchedules(ctx, t, c, id, spec, me)

	// A notification without addresses is stored as sent.
	spec.Notify = true
	set(ctx, t, c, id, spec)

	// A rename, the notification and enable are set in place.
	spec.Name, spec.Notify, spec.NotifyMail, spec.NotifyOnError = name("a2"), true, []string{"a@example.com", "b@example.com"}, true
	set(ctx, t, c, id, spec)

	spec.Enabled = true
	set(ctx, t, c, id, spec)

	spec.Enabled, spec.Notify, spec.NotifyMail, spec.NotifyOnError = false, false, nil, false
	set(ctx, t, c, id, spec)

	// A script is stored byte for byte: quotes, $, a backslash, non-ASCII
	// text, CRLF and trailing newlines.
	spec.Script = fidelity
	set(ctx, t, c, id, spec)

	spec.Script = "true"
	set(ctx, t, c, id, spec)

	// An owner DSM does not know, and root through the plain API, are
	// refused.
	for _, owner := range []string{name("nobody"), task.RootOwner} {
		bad := spec
		bad.Name, bad.Owner = name("bad"), owner

		if err := c.Call(ctx, task.MethodScheduledCreate, scheduledParams(t, bad, me), nil); client.ErrorCode(err) != task.CodeScheduledFailed {
			t.Errorf("a create owned by %s through the plain API answered %v, want code %d", owner, err, task.CodeScheduledFailed)
		}
	}

	// .Root refuses a write without a confirmation; with one it creates a
	// root task, which the plain API can give back to the account.
	rootSpec := spec
	rootSpec.Name, rootSpec.Owner = name("root"), task.RootOwner

	if err := c.Call(ctx, task.MethodScheduledRootCreate, scheduledParams(t, rootSpec, me), nil); client.ErrorCode(err) != task.CodeNotConfirmed {
		t.Errorf("a .Root create without a confirmation answered %v, want code %d", err, task.CodeNotConfirmed)
	}

	rootID, err := task.CreateScheduled(ctx, c, rootSpec)
	if err != nil {
		t.Fatalf("create owned by root: %v", err)
	}

	rl, _, err := task.FindScheduled(ctx, c, rootID)
	if err != nil || dsmtest.Str(rl.Owner) != task.RootOwner {
		t.Errorf("a root task lists owner %s, %v", dsmtest.Str(rl.Owner), err)
	}

	set(ctx, t, c, rootID, func() task.ScheduledSpec { s := rootSpec; s.Owner = me; return s }())
	set(ctx, t, c, rootID, rootSpec)

	if err := task.DeleteScheduled(ctx, c, rootID, task.RealOwnerOf(rl)); err != nil {
		t.Errorf("delete of a root task through the plain API: %v", err)
	}

	// A run is kept in the history, newest first, also for a disabled task
	// and without saved output; a failing script reports its exit code.
	runs := waitRuns(ctx, t, c, id, 0)
	if len(runs) != 0 {
		t.Errorf("a task that never ran has %d runs", len(runs))
	}

	l, _, _ = task.FindScheduled(ctx, c, id)

	if err := task.RunScheduled(ctx, c, id, task.RealOwnerOf(l)); err != nil {
		t.Fatalf("run: %v", err)
	}

	if runs := waitRuns(ctx, t, c, id, 1); len(runs) != 1 || runs[0].ExitType != "normal" || runs[0].ExitCode != 0 || runs[0].Failed() {
		t.Errorf("history after a run = %+v", runs)
	}

	spec.Script = "exit 3"
	set(ctx, t, c, id, spec)

	// DSM listed two runs that started in the same second oldest first, so
	// the second run starts in a later second.
	time.Sleep(time.Second)

	if err := task.RunScheduled(ctx, c, id, ""); err != nil {
		t.Fatalf("run without real_owner: %v", err)
	}

	if runs := waitRuns(ctx, t, c, id, 2); len(runs) != 2 || runs[0].ExitCode != 3 || !runs[0].Failed() || runs[1].ExitCode != 0 {
		t.Errorf("history after a failing run = %+v", runs)
	}

	// run refuses a real_owner other than the list's.
	if err := task.RunScheduled(ctx, c, id, name("someone")); client.ErrorCode(err) != task.CodeScheduledRunFailed {
		t.Errorf("a run naming another real_owner answered %v, want code %d", err, task.CodeScheduledRunFailed)
	}

	if err := task.DeleteScheduled(ctx, c, id, task.RealOwnerOf(l)); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, found, err := task.FindScheduled(ctx, c, id); err != nil || found {
		t.Errorf("after delete, find = %v, %v", found, err)
	}

	// A deleted id: get and set answer 4801, delete 4802, run 4803, and the
	// history is empty.
	if _, err := task.GetScheduled(ctx, c, id, ""); client.ErrorCode(err) != task.CodeScheduledNotFound {
		t.Errorf("get of a deleted task answered %v", err)
	}

	if err := task.SetScheduled(ctx, c, id, "", spec); client.ErrorCode(err) != task.CodeScheduledNotFound {
		t.Errorf("set of a deleted task answered %v", err)
	}

	if err := task.DeleteScheduled(ctx, c, id, ""); client.ErrorCode(err) != task.CodeScheduledDeleteFailed {
		t.Errorf("delete of a deleted task answered %v", err)
	}

	if err := task.RunScheduled(ctx, c, id, ""); client.ErrorCode(err) != task.CodeScheduledRunFailed {
		t.Errorf("run of a deleted task answered %v", err)
	}

	if runs, err := task.ScheduledRuns(ctx, c, id); err != nil || len(runs) != 0 {
		t.Errorf("history of a deleted task = %+v, %v", runs, err)
	}
}

// refusedSchedules sends schedules the family refuses before sending: DSM
// raises the last hour of a repeat to the first hour, and refuses a monthly
// schedule without a week.
func refusedSchedules(ctx context.Context, t *testing.T, c *client.Client, id int64, spec task.ScheduledSpec, me string) {
	t.Helper()

	send := func(key string, value any) error {
		p := scheduledParams(t, spec, me)
		p["id"] = id
		delete(p, "type")

		schedule, ok := p["schedule"].(map[string]any)
		if !ok {
			t.Fatalf("the schedule sent is %T", p["schedule"])
		}

		schedule[key] = value

		return c.Call(ctx, task.MethodScheduledSet, p, nil)
	}

	spec.Schedule = task.Schedule{Frequency: task.FrequencyDaily, DateRepeat: "none", Hour: 10, RepeatHours: 2, RepeatUntilHour: 12}

	if err := send("last_work_hour", 5); err != nil {
		t.Errorf("a last hour before the first answered %v", err)
	}

	got, err := task.GetScheduled(ctx, c, id, "")
	if err != nil || got.Schedule.RepeatUntilHour != 10 {
		t.Errorf("a last hour of 5 with the first hour 10 = %+v, %v; want 10", got.Schedule, err)
	}

	spec.Schedule = task.Schedule{Frequency: task.FrequencyMonthly, DaysOfWeek: []string{"sunday"}, WeeksOfMonth: []string{"first"}, DateRepeat: "none", Hour: 2}

	if err := send("monthly_week", []string{}); client.ErrorCode(err) != task.CodeEventFailed {
		t.Errorf("a monthly schedule without a week answered %v, want code %d", err, task.CodeEventFailed)
	}
}

func triggeredContract(ctx context.Context, t *testing.T, c *client.Client, me string, name func(string) string) {
	t.Helper()

	u, found, err := user.Find(ctx, c, me)
	if err != nil || !found {
		t.Fatalf("the signed-in account %v, %v", found, err)
	}

	a := task.TriggeredSpec{Name: name("ea"), Owner: me, OwnerUID: *u.UID, Event: "bootup", Script: "true"}

	if err := task.CreateTriggered(ctx, c, a); err != nil {
		t.Fatalf("create triggered: %v", err)
	}

	findTriggered(ctx, t, c, a)

	// A taken name answers 117, DSM's code for a busy system too.
	if err := task.CreateTriggered(ctx, c, a); client.ErrorCode(err) != task.CodeEventFailed {
		t.Errorf("a create with a taken name answered %v, want code %d", err, task.CodeEventFailed)
	}

	b := task.TriggeredSpec{Name: name("eb"), Owner: me, OwnerUID: *u.UID, Event: "bootup", DependsOn: []string{a.Name}, Script: "true",
		Notify: true, NotifyMail: []string{"a@example.com"}, NotifyOnError: true}

	if err := task.CreateTriggered(ctx, c, b); err != nil {
		t.Fatalf("create triggered with a dependency: %v", err)
	}

	findTriggered(ctx, t, c, b)

	b.Enabled, b.Script = true, "echo b"
	setTriggered(ctx, t, c, b)

	b.Enabled, b.Notify, b.NotifyMail, b.NotifyOnError = false, false, nil, false
	setTriggered(ctx, t, c, b)

	// A script is stored byte for byte, but DSM answers HTTP 502 for one with
	// a %, which the family refuses before sending.
	b.Script = strings.ReplaceAll(fidelity, "printf '%s\\n' x", "echo x")
	setTriggered(ctx, t, c, b)

	b.Script = fidelity
	if err := task.SetTriggered(ctx, c, b); err == nil || !strings.Contains(err.Error(), "contains %") {
		t.Errorf("a script with %% was not refused before sending: %v", err)
	}

	// Longer than a scheduled task's script may be; and the event changes in
	// place, which DSM's UI does not offer.
	b.Script, b.Event = strings.Repeat("true\n", 4000), "shutdown"
	setTriggered(ctx, t, c, b)

	b.Script, b.Event = "echo b", a.Event
	setTriggered(ctx, t, c, b)

	// A name may be longer than DSM's UI allows and hold brackets, also as a
	// dependency.
	long := a
	long.Name = name("e[" + strings.Repeat("l", 130) + "]")

	if err := task.CreateTriggered(ctx, c, long); err != nil {
		t.Fatalf("create triggered with a long name: %v", err)
	}

	findTriggered(ctx, t, c, long)

	b.DependsOn = []string{long.Name, a.Name}
	setTriggered(ctx, t, c, b)

	if err := task.DeleteTriggered(ctx, c, long.Name); err != nil {
		t.Errorf("delete triggered with a long name: %v", err)
	}

	b.DependsOn = []string{a.Name}
	findTriggered(ctx, t, c, b)

	// While a triggered task exists, the scheduled-task list leaves out
	// real_owner and lists triggered tasks with ids of their own.
	listed, err := task.List(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	for _, l := range listed {
		if l.Name == a.Name && (!l.Triggered() || l.ID == nil || dsmtest.Str(l.NextTriggerTime) != "bootup") {
			t.Errorf("the scheduled-task list shows the triggered task as %+v", l)
		}

		if l.RealOwner != nil {
			t.Errorf("with a triggered task present, the list gives %s real_owner %s", l.Name, *l.RealOwner)
		}
	}

	// A set of a name DSM does not have answers success and creates
	// nothing; so do a run and a delete.
	missing := a
	missing.Name = name("missing")

	if err := task.SetTriggered(ctx, c, missing); err != nil {
		t.Errorf("set of a missing task: %v", err)
	}

	if _, found, err := task.FindTriggered(ctx, c, missing.Name); err != nil || found {
		t.Errorf("set of a missing task made one: %v, %v", found, err)
	}

	if err := task.RunTriggered(ctx, c, missing.Name); err != nil {
		t.Errorf("run of a missing task: %v", err)
	}

	if runs, err := task.TriggeredRuns(ctx, c, missing.Name); err != nil || len(runs) != 0 {
		t.Errorf("results of a missing task = %+v, %v", runs, err)
	}

	// A run of a disabled boot-up task runs its script only.
	if runs, err := task.TriggeredRuns(ctx, c, a.Name); err != nil || len(runs) != 0 {
		t.Errorf("results of a task that never ran = %+v, %v", runs, err)
	}

	if err := task.RunTriggered(ctx, c, a.Name); err != nil {
		t.Fatalf("run triggered: %v", err)
	}

	runs := waitTriggered(ctx, t, c, a.Name, 1)
	if len(runs) != 1 || runs[0].ExitType != "normal" || runs[0].ExitCode != 0 {
		t.Errorf("results after a run = %+v", runs)
	}

	// Root: the plain API refuses it with 117, .Root without a confirmation
	// with 152; with one it creates the task, which the plain API gives back
	// to the account and .Root takes again.
	r := task.TriggeredSpec{Name: name("er"), Owner: task.RootOwner, Event: "bootup", Script: "true"}

	if err := c.Call(ctx, task.MethodEventCreate, triggeredParams(r), nil); client.ErrorCode(err) != task.CodeEventFailed {
		t.Errorf("a root create through the plain API answered %v", err)
	}

	if err := c.Call(ctx, task.MethodEventRootCreate, triggeredParams(r), nil); client.ErrorCode(err) != task.CodeNotConfirmed {
		t.Errorf("a .Root create without a confirmation answered %v", err)
	}

	if err := task.CreateTriggered(ctx, c, r); err != nil {
		t.Fatalf("create triggered owned by root: %v", err)
	}

	findTriggered(ctx, t, c, r)

	r.Owner, r.OwnerUID = me, *u.UID
	setTriggered(ctx, t, c, r)

	r.Owner, r.OwnerUID = task.RootOwner, 0
	setTriggered(ctx, t, c, r)

	// A shutdown task is created like any other; the scenario never fires
	// its event.
	d := task.TriggeredSpec{Name: name("ed"), Owner: me, OwnerUID: *u.UID, Event: "shutdown", Script: "true"}

	if err := task.CreateTriggered(ctx, c, d); err != nil {
		t.Fatalf("create shutdown task: %v", err)
	}

	findTriggered(ctx, t, c, d)

	// Deleting a task drops it from the dependencies of others; a second
	// delete answers success.
	for _, n := range []string{a.Name, a.Name, r.Name, d.Name} {
		if err := task.DeleteTriggered(ctx, c, n); err != nil {
			t.Errorf("delete %s: %v", n, err)
		}
	}

	b.DependsOn = nil
	findTriggered(ctx, t, c, b)

	if err := task.DeleteTriggered(ctx, c, b.Name); err != nil {
		t.Errorf("delete: %v", err)
	}

	for _, n := range []string{a.Name, b.Name, r.Name, d.Name} {
		if _, found, err := task.FindTriggered(ctx, c, n); err != nil || found {
			t.Errorf("after delete, %s found = %v, %v", n, found, err)
		}
	}
}

func get(ctx context.Context, t *testing.T, c *client.Client, l task.Listed) task.Scheduled {
	t.Helper()

	got, err := task.GetScheduled(ctx, c, *l.ID, task.RealOwnerOf(l))
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	return got
}

func set(ctx context.Context, t *testing.T, c *client.Client, id int64, spec task.ScheduledSpec) {
	t.Helper()

	l, found, err := task.FindScheduled(ctx, c, id)
	if err != nil || !found {
		t.Fatalf("find %d: %v, %v", id, found, err)
	}

	if err := task.SetScheduled(ctx, c, id, task.RealOwnerOf(l), spec); err != nil {
		t.Fatalf("set %+v: %v", spec.Schedule, err)
	}

	if got := get(ctx, t, c, l); !matches(got, spec) {
		t.Errorf("after set %+v, get = %+v (schedule %+v, %v)", spec, got, got.Schedule, got.ScheduleErr)
	}
}

func matches(got task.Scheduled, spec task.ScheduledSpec) bool {
	return got.Name == spec.Name && got.Owner == spec.Owner && got.Enabled == spec.Enabled && got.Type == task.TypeScript &&
		got.Schedule != nil && got.Schedule.Equal(spec.Schedule) && dsmtest.Str(got.Script) == spec.Script &&
		dsmtest.True(got.Notify) == spec.Notify && dsmtest.True(got.NotifyOnError) == spec.NotifyOnError &&
		(!spec.Notify || dsmtest.Str(got.NotifyMail) == joinMail(spec.NotifyMail))
}

func joinMail(m []string) string {
	out := ""
	for i, s := range m {
		if i > 0 {
			out += ","
		}

		out += s
	}

	return out
}

// scheduledParams are a create's parameters, for calls the scenario sends
// without the family's routing.
func scheduledParams(t *testing.T, spec task.ScheduledSpec, me string) client.Params {
	t.Helper()

	schedule, err := spec.Schedule.Encode()
	if err != nil {
		t.Fatal(err)
	}

	return client.Params{
		"name": spec.Name, "owner": spec.Owner, "real_owner": me, "enable": false, "type": task.TypeScript, "schedule": schedule,
		"extra": map[string]any{"notify_enable": false, "notify_mail": "", "notify_if_error": false, "script": "true"},
	}
}

func triggeredParams(spec task.TriggeredSpec) client.Params {
	return client.Params{
		"task_name": spec.Name, "owner": map[string]string{task.RootUID: task.RootOwner}, "event": spec.Event, "depend_on_task": "",
		"enable": false, "notify_enable": false, "notify_mail": "", "notify_if_error": false, "operation_type": "script", "operation": "true",
	}
}

// waitRuns reads the task's history until it holds n runs that ended.
func waitRuns(ctx context.Context, t *testing.T, c *client.Client, id int64, n int) []task.Run {
	t.Helper()

	var runs []task.Run

	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
		var err error
		if runs, err = task.ScheduledRuns(ctx, c, id); err != nil {
			t.Fatalf("history: %v", err)
		}

		if (len(runs) >= n && !slices.ContainsFunc(runs, task.Run.Running)) || time.Now().After(deadline) {
			return runs
		}
	}
}

func waitTriggered(ctx context.Context, t *testing.T, c *client.Client, name string, n int) []task.Run {
	t.Helper()

	var runs []task.Run

	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
		var err error
		if runs, err = task.TriggeredRuns(ctx, c, name); err != nil {
			t.Fatalf("results: %v", err)
		}

		if (len(runs) >= n && !slices.ContainsFunc(runs, task.Run.Running)) || time.Now().After(deadline) {
			return runs
		}
	}
}

func findTriggered(ctx context.Context, t *testing.T, c *client.Client, spec task.TriggeredSpec) {
	t.Helper()

	got, found, err := task.FindTriggered(ctx, c, spec.Name)
	if err != nil || !found {
		t.Fatalf("find %s: %v, %v", spec.Name, found, err)
	}

	uid := strconv.FormatInt(spec.OwnerUID, 10)
	if spec.Owner == task.RootOwner {
		uid = task.RootUID
	}

	if got.Owner != spec.Owner || got.OwnerUID != uid || got.Event != spec.Event || got.Enabled != spec.Enabled ||
		got.OperationType != task.OperationScript || got.Script != spec.Script || !slices.Equal(got.DependsOn, spec.DependsOn) ||
		dsmtest.True(got.Notify) != spec.Notify || dsmtest.True(got.NotifyOnError) != spec.NotifyOnError ||
		(spec.Notify && dsmtest.Str(got.NotifyMail) != joinMail(spec.NotifyMail)) {
		t.Errorf("triggered task %s = %+v, want %+v", spec.Name, got, spec)
	}
}

func setTriggered(ctx context.Context, t *testing.T, c *client.Client, spec task.TriggeredSpec) {
	t.Helper()

	if err := task.SetTriggered(ctx, c, spec); err != nil {
		t.Fatalf("set triggered: %v", err)
	}

	findTriggered(ctx, t, c, spec)
}

func TestTaskContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})

	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.TaskScheduler", "SYNO.Core.EventScheduler")
}

func TestAccTaskContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ScheduledTasks, acctest.TriggeredTasks)

	contract(t, c, token)
}

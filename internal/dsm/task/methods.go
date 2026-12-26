// Package task is DSM's Task Scheduler: scheduled tasks
// (SYNO.Core.TaskScheduler) and tasks triggered by boot or shutdown
// (SYNO.Core.EventScheduler), with their .Root twins, which write tasks that
// run as root after the account's password is confirmed again.
package task

import "github.com/emberstack/terraform-provider-synology/internal/client"

const (
	scheduledAPI     = "SYNO.Core.TaskScheduler"
	scheduledRootAPI = "SYNO.Core.TaskScheduler.Root"
	eventAPI         = "SYNO.Core.EventScheduler"
	eventRootAPI     = "SYNO.Core.EventScheduler.Root"
)

// Codes DSM answers on SYNO.Core.TaskScheduler and its .Root twin.
const (
	// CodeScheduledFailed answers a call without its parameters, a plain
	// create or set whose owner is root (errors "Root need run on
	// SYNO.Core.TaskScheduler.Root."), and an owner that is no local user
	// (errors "Invalid owner [<name>]"). DSM did not act.
	CodeScheduledFailed = 4800
	// CodeScheduledNotFound answers get and set of an id DSM does not have.
	CodeScheduledNotFound = 4801
	// CodeScheduledDeleteFailed answers a delete of an id DSM does not have.
	CodeScheduledDeleteFailed = 4802
	// CodeScheduledRunFailed answers a run of an id DSM does not have, or
	// naming a real_owner other than the list's.
	CodeScheduledRunFailed = 4803
	// CodeScheduledSaveFailed answers a create or set DSM could not save
	// (DSM's UI; not seen on DSM).
	CodeScheduledSaveFailed = 4804
	// CodeNotConfirmed answers a .Root write without a confirmation token
	// from SYNO.Core.User.PasswordConfirm in the same session, or with one
	// DSM did not issue.
	CodeNotConfirmed = 152
)

// Codes DSM answers on SYNO.Core.EventScheduler and its .Root twin.
const (
	// CodeEventFailed answers a create for a name that is taken (errors
	// "DUPLICATE_PRIMARY_KEY"), and a plain create or set whose owner is
	// root. It is also DSM's code for a busy system, so the client treats it
	// as an unknown outcome. A set, run or delete of a name DSM does not have
	// answers success and does nothing.
	CodeEventFailed = 117
)

var (
	scheduledCodes = map[int]string{
		CodeScheduledFailed:       "DSM refused the task; a root-owned task must be written through SYNO.Core.TaskScheduler.Root",
		CodeScheduledNotFound:     "no such task",
		CodeScheduledDeleteFailed: "no such task",
		CodeScheduledRunFailed:    "no such task",
		CodeScheduledSaveFailed:   "DSM could not save the task",
		CodeNotConfirmed:          "DSM did not accept the password confirmation",
	}
	eventCodes = map[int]string{
		CodeNotConfirmed: "DSM did not accept the password confirmation",
		CodeEventFailed:  "DSM refused the task, such as for a name another task has, or the system is busy",
	}
)

// Guard checks. Scheduled tasks are keyed by id, which is unique on DSM
// whatever real_owner a call names; every id read is registered with the
// guard under the task's name, in the scope of the plain API, which the .Root
// writes share. Triggered tasks are keyed by name.
var (
	scheduledCreateChecks = []client.Check{{Param: "name", Is: client.IsName}}
	scheduledSetChecks    = []client.Check{
		{Param: "name", Is: client.IsName},
		{Param: "id", Is: client.IsSeenID, Scope: scheduledAPI},
	}
	scheduledTasksChecks = []client.Check{{Param: "tasks", At: "[].id", Is: client.IsSeenID, Scope: scheduledAPI}}
	eventChecks          = []client.Check{{Param: "task_name", Is: client.IsName}}
)

// The scheduled-task methods. Every parameter is JSON text. list v3 answers
// {tasks, total} with every task of every kind (scripts, recycle-bin
// emptying, beeps, triggered tasks), pages with offset and limit (-1 for
// all), and gives real_owner "root" for a task an administrator created,
// except while any triggered task exists, when it leaves real_owner out of
// every task. get v4 answers the whole task, echoing whatever real_owner the
// call named and otherwise ignoring it; its schedule carries version 4,
// which the UI never sends back. create and set v4 send the whole task and
// answer {id}; set honours enable and renames in place. DSM validates the
// owner, and that a monthly schedule names a week: it stores any schedule
// numbers, but raises the last hour of a repeat to the first hour, and loses a
// script longer than 8192 bytes, or its whole task. delete and run v2 name tasks by
// {id, real_owner}, with real_owner optional, and answer without data. Ids
// are reused: a new task gets the id of a deleted one. Names need not be
// unique. A task whose owner is root is created and set through .Root with a
// confirmation token, which DSM accepted twice in one session; changing it
// back to another owner, its deletion and its run go through the plain API.
// run starts the script in the background, also for a disabled task, and the
// history keeps every run, newest first, without output unless DSM saves it;
// a script that exits with a non-zero code reads as exit type "by_signal".
var (
	MethodScheduledList = client.Method{API: scheduledAPI, Name: "list", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodScheduledGet  = client.Method{
		API: scheduledAPI, Name: "get", Versions: []int{4}, Format: client.FormatJSON, Kind: client.KindRead, Codes: scheduledCodes,
	}
	MethodScheduledHistory = client.Method{
		API: scheduledAPI, Name: "get_history_status_list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: scheduledCodes,
	}

	MethodScheduledCreate = client.Method{
		API: scheduledAPI, Name: "create", Versions: []int{4}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: scheduledCodes,
		Checks: scheduledCreateChecks,
	}
	MethodScheduledSet = client.Method{
		API: scheduledAPI, Name: "set", Versions: []int{4}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: scheduledCodes,
		Checks: scheduledSetChecks,
	}
	MethodScheduledRootCreate = client.Method{
		API: scheduledRootAPI, Name: "create", Versions: []int{4}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: scheduledCodes,
		Checks: scheduledCreateChecks,
	}
	MethodScheduledRootSet = client.Method{
		API: scheduledRootAPI, Name: "set", Versions: []int{4}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: scheduledCodes,
		Checks: scheduledSetChecks,
	}
	MethodScheduledDelete = client.Method{
		API: scheduledAPI, Name: "delete", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: scheduledCodes,
		Checks: scheduledTasksChecks,
	}
	MethodScheduledRun = client.Method{
		API: scheduledAPI, Name: "run", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: scheduledCodes,
		Checks: scheduledTasksChecks,
	}
)

// The triggered-task methods, all v1 with JSON parameters. list answers a
// bare array of whole tasks, script included, without paging. A task is
// named by task_name, its owner is an object {"<uid>": "<name>"}, which DSM
// stores without checking either, and so are the event (DSM 7.4.1 offers
// bootup and shutdown) and depend_on_task, "[a][b]". create, set, delete and
// run answer success without data; deleting a task drops it from the
// depend_on_task of others. run runs the script only, also for a disabled
// task; result_list answers the runs oldest first, or no data before the
// first. Writes of a root-owned task go through .Root with a confirmation.
var (
	MethodEventList = client.Method{
		API: eventAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: eventCodes,
		KeyedShapes: []string{"owner"},
	}
	MethodEventResults = client.Method{
		API: eventAPI, Name: "result_list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: eventCodes,
	}

	MethodEventCreate = client.Method{
		API: eventAPI, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: eventCodes, Checks: eventChecks,
	}
	MethodEventSet = client.Method{
		API: eventAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: eventCodes, Checks: eventChecks,
	}
	MethodEventRootCreate = client.Method{
		API: eventRootAPI, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: eventCodes, Checks: eventChecks,
	}
	MethodEventRootSet = client.Method{
		API: eventRootAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: eventCodes, Checks: eventChecks,
	}
	MethodEventDelete = client.Method{
		API: eventAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: eventCodes, Checks: eventChecks,
	}
	MethodEventRun = client.Method{
		API: eventAPI, Name: "run", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: eventCodes, Checks: eventChecks,
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodScheduledList, MethodScheduledGet, MethodScheduledHistory,
	MethodScheduledCreate, MethodScheduledSet, MethodScheduledRootCreate, MethodScheduledRootSet,
	MethodScheduledDelete, MethodScheduledRun,
	MethodEventList, MethodEventResults,
	MethodEventCreate, MethodEventSet, MethodEventRootCreate, MethodEventRootSet, MethodEventDelete, MethodEventRun,
}

// Package storage is SYNO.Core.Storage.Volume, .Pool and .Disk, read only,
// the maintenance schedules of SYNO.Storage.CGI.Storage and
// SYNO.Storage.CGI.BtrfsDedupe: data scrubbing, space reclamation and
// deduplication hours, and the S.M.A.R.T. test tasks of
// SYNO.Storage.CGI.Smart.Scheduler.
package storage

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	volumeAPI  = "SYNO.Core.Storage.Volume"
	poolAPI    = "SYNO.Core.Storage.Pool"
	diskAPI    = "SYNO.Core.Storage.Disk"
	storageAPI = "SYNO.Storage.CGI.Storage"
	dedupeAPI  = "SYNO.Storage.CGI.BtrfsDedupe"

	smartSchedulerAPI = "SYNO.Storage.CGI.Smart.Scheduler"
)

// Codes DSM answers on SYNO.Storage.CGI.Smart.Scheduler.
const (
	// CodeSmartTestFailed answers a get, set or delete of an id DSM does not
	// have, and a set whose name another test task has. DSM did not act. It
	// is also DSM's code for a busy system, so the client treats it as an
	// unknown outcome: the list decides what DSM holds.
	CodeSmartTestFailed = 117
)

var smartTestCodes = map[int]string{
	CodeSmartTestFailed: "DSM refused the test task, such as for a name another test task has or an id it does not have, or the system is busy",
}

// Lock is the key of the in-process lock every write to
// SYNO.Storage.CGI.Storage holds, from the read before it to the read that
// confirms it: the scrubbing and space reclamation schedules live in the same
// Storage Manager configuration.
const Lock = storageAPI

// Storage Manager answers a volume list and its load_info only when it has
// looked at every disk; its UI waits 6 and 10 minutes.
const (
	volumeListTimeout = 6 * time.Minute
	loadInfoTimeout   = 10 * time.Minute
)

// The volume, pool and disk lists. Volume list, with offset 0, limit -1,
// location "internal" and option "include_cold_storage", answers {volumes,
// total, offset}; sizes are decimal strings. Pool list and Disk list, with
// offset 0 and limit -1, answer {pools} and {disks} without a total. A
// virtual DSM has no pools or disks; their item shapes are unrecorded.
var (
	MethodVolumeList = client.Method{API: volumeAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Timeout: volumeListTimeout}
	MethodPoolList   = client.Method{API: poolAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodDiskList   = client.Method{API: diskAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
)

// The schedules. get_schedule_plan answers {schedule: {interval, start_time,
// next_start_time, schedule_enabled, run_time_option, schedule_plan,
// sche_pool_order, sche_is_running}}; while the schedule is off, DSM keeps
// interval 0, start_time 0 and run_all_time, and ignores the plan it is sent.
// set_data_scrubbing_schedule takes every space DSM can scrub on a schedule,
// each {space_path, scheduled "1" or "0"}, and the scheduled ones' space
// paths in run order, joined by spaces; an unknown space answers 117. So does
// an empty order while the plan has no interval, but DSM applies it.
// set_schedule_plan takes set_new_schedule, start_time (epoch seconds),
// schedule_plan, interval, scheEnabled (0 or 1) and runTimeOption; it stores
// start_time either way, but plans the next run from it only with
// set_new_schedule true. Storage Manager sends both writes in that order.
// load_info answers Storage Manager's whole view; the provider reads the
// spaces it can schedule from it. get_space_reclaim_schedule answers
// {schedule_table, run_time_option, delay_end_time};
// set_space_reclaim_schedule takes schedule_table, which may hold no hour, and
// run_time_option.
// BtrfsDedupe get_schedule_plan and set_schedule_plan carry one
// schedule_plan.
//
// A schedule plan is 168 characters, "1" for an hour a task may run: 24 per
// day, Sunday first, as Storage Manager's own grid reads it.
var (
	MethodLoadInfo = client.Method{API: storageAPI, Name: "load_info", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Timeout: loadInfoTimeout}

	MethodScrubbingGet = client.Method{API: storageAPI, Name: "get_schedule_plan", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodScrubbingSet = client.Method{
		API: storageAPI, Name: "set_schedule_plan", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
	}
	MethodScrubbingSpacesSet = client.Method{
		API: storageAPI, Name: "set_data_scrubbing_schedule", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
	}

	MethodReclaimGet = client.Method{API: storageAPI, Name: "get_space_reclaim_schedule", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodReclaimSet = client.Method{
		API: storageAPI, Name: "set_space_reclaim_schedule", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
	}

	MethodDedupeGet = client.Method{API: dedupeAPI, Name: "get_schedule_plan", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodDedupeSet = client.Method{
		API: dedupeAPI, Name: "set_schedule_plan", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
	}
)

// Guard checks of the test tasks. A task is keyed by id; every id read is
// registered with the guard under the task's name. set carries the task twice,
// as basic and as app.
var (
	smartTestCreateChecks = []client.Check{
		{Param: "basic", At: "task_name", Is: client.IsName},
		{Param: "app", At: "task_name", Is: client.IsName},
	}
	smartTestSetChecks = []client.Check{
		{Param: "basic", At: "task_name", Is: client.IsName},
		{Param: "app", At: "task_name", Is: client.IsName},
		{Param: "basic", At: "id", Is: client.IsSeenID},
		{Param: "app", At: "id", Is: client.IsSeenID},
	}
)

// The drive test tasks of Storage Manager (HDD/SSD > Settings > Test
// Scheduler), all v1 with JSON parameters, as Storage Manager's own page
// calls them. They are Task Scheduler tasks: they share its ids, and
// SYNO.Core.TaskScheduler lists them with type "custom". list answers
// {items, total}, each item with id, task_name, enabled and the text DSM
// shows. get takes an id and answers {task: [{basic, app, schedule}]}: basic
// holds id, task_name, owner and enabled ("on" when it is), app the test
// (test_type "smart" for a S.M.A.R.T. test, test_style "quick" or "extend",
// test_range "all" or "sel" with selected_disks, and the same for IronWolf
// tests as adv_test_range and selected_adv_disks), and schedule the keys of
// SmartTestSchedule. Id -1 answers the values of a new task, which Storage
// Manager's form starts from. set takes basic and app, which Storage Manager
// sends as the same object (id as text, "-1" to create; test_type, task_name,
// owner, enabled as "true" or "false", test_style, test_range,
// adv_test_range), and schedule, and answers without data, so a create names
// no task. It writes the whole task, honours enabled and renames in place.
// DSM keeps the app object as it was sent, its id included, so a task made by
// set holds "-1" there. On days of the week DSM stores the day the write was
// made as the date and repeat 0, whatever it was sent. delete takes tasks, a
// list of ids, and answers without data. The names of test tasks are unique:
// a set with a taken name answers 117, and so do get, set and delete of an id
// DSM does not have, none of which makes a task.
var (
	MethodSmartTestList = client.Method{API: smartSchedulerAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSmartTestGet  = client.Method{
		API: smartSchedulerAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: smartTestCodes,
	}

	MethodSmartTestCreate = client.Method{
		API: smartSchedulerAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: smartTestCodes,
		Checks: smartTestCreateChecks,
	}
	MethodSmartTestSet = client.Method{
		API: smartSchedulerAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: smartTestCodes,
		Checks: smartTestSetChecks,
	}
	MethodSmartTestDelete = client.Method{
		API: smartSchedulerAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: smartTestCodes,
		Checks: []client.Check{{Param: "tasks", At: "[]", Is: client.IsSeenID}},
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodVolumeList, MethodPoolList, MethodDiskList,
	MethodLoadInfo, MethodScrubbingGet, MethodScrubbingSet, MethodScrubbingSpacesSet, MethodReclaimGet, MethodReclaimSet,
	MethodDedupeGet, MethodDedupeSet,
	MethodSmartTestList, MethodSmartTestGet, MethodSmartTestCreate, MethodSmartTestSet, MethodSmartTestDelete,
}

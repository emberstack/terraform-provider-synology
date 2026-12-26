// Package storage is SYNO.Core.Storage.Volume, .Pool and .Disk, read only,
// and the maintenance schedules of SYNO.Storage.CGI.Storage and
// SYNO.Storage.CGI.BtrfsDedupe: data scrubbing, space reclamation and
// deduplication hours.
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
)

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

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodVolumeList, MethodPoolList, MethodDiskList,
	MethodLoadInfo, MethodScrubbingGet, MethodScrubbingSet, MethodScrubbingSpacesSet, MethodReclaimGet, MethodReclaimSet,
	MethodDedupeGet, MethodDedupeSet,
}

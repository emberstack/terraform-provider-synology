package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Storage (SYNO.Core.Storage.Volume, .Pool, .Disk) and Storage Manager's
// maintenance schedules (SYNO.Storage.CGI.Storage, .BtrfsDedupe). The fake
// starts as a virtual DSM does: one Btrfs volume, /volume1, that is its own
// storage space /dev/sdb1, no pools or disks, scrubbing off with every hour
// allowed, and DSM's default dedupe hours (weekends, and weekday nights).

// fakeVolume is one volume and the storage space it lives on.
type fakeVolume struct {
	path, fsType string
	id           int
	size, free   int64
	space        string
	scheduled    bool
	// pool is the id of the storage pool the volume is on; "" for none.
	pool string
	// attrs overrides fields Volume list reports (SetVolume).
	attrs map[string]any
}

// FakeScrubbing is the scrubbing schedule as get_schedule_plan answers it.
type FakeScrubbing struct {
	Interval      int64
	StartTime     int64
	NextStartTime int64
	Enabled       bool
	RunTimeOption string
	Plan          string
	Order         []string
}

// fakeScrubPool is a storage pool as Storage Manager's load_info lists it.
type fakeScrubPool struct {
	id, space              string
	schedulable, scheduled bool
}

type storageState struct {
	volumes []*fakeVolume
	// scrubPools are load_info's storage pools; a virtual DSM has none.
	scrubPools []*fakeScrubPool
	// newSchedule is the set_new_schedule of the last set_schedule_plan.
	newSchedule *bool
	pools       []map[string]any
	disks       []map[string]any
	scrubbing   FakeScrubbing
	dedupe      string
	// reclaim is the space reclamation plan and its run-time option.
	reclaim, reclaimOption string
}

// The default dedupe plan DSM 7.4.1 has: Sunday and Saturday whole, weekdays
// before 07:00 and from 20:00.
const defaultDedupePlan = "111111111111111111111111111111100000000000001111111111100000000000001111111111100000000000001111111111100000000000001111111111100000000000001111111111111111111111111111"

var schedulePlan = regexp.MustCompile(`^[01]{168}$`)

func init() {
	register(map[string]API{
		"SYNO.Core.Storage.Volume":     {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Storage.Pool":       {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Storage.Disk":       {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Storage.CGI.Storage":     {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Storage.CGI.BtrfsDedupe": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		smartSchedulerAPI:              {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, _ string, form url.Values) bool {
		if !strings.HasPrefix(key, "SYNO.Core.Storage.") && !strings.HasPrefix(key, "SYNO.Storage.CGI.") {
			return false
		}

		if method, ok := strings.CutPrefix(key, storageManagerAPI+"."); ok {
			defer f.enterSerial(storageManagerWrites, key, strings.HasPrefix(method, "set_"))()
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		if method, ok := strings.CutPrefix(key, smartSchedulerAPI+"."); ok {
			f.smartTest(w, method, form)
			return true
		}

		f.storage(w, key, form)

		return true
	})
}

// storageManagerAPI holds Storage Manager's configuration: the scrubbing and
// space reclamation schedules.
const storageManagerAPI = "SYNO.Storage.CGI.Storage"

// storageManagerWrites is the group of storageManagerAPI's writes.
const storageManagerWrites = "storage manager"

// CheckSerialStorageWrites holds every SYNO.Storage.CGI.Storage write a while
// and fails the test when another call to that API arrives meanwhile: the
// scrubbing and space reclamation schedules live in one Storage Manager
// configuration, and the provider holds one lock from the read before such a
// write to the read that confirms it.
func (f *Fake) CheckSerialStorageWrites() {
	f.checkSerialWrites(storageManagerWrites, &serialWrites{reads: true})
}

// storageInfo returns the storage state. Callers hold f.mu.
func (f *Fake) storageInfo() *storageState {
	return familyState(f, "storage", func() *storageState {
		return &storageState{
			volumes: []*fakeVolume{{path: "/volume1", fsType: "btrfs", id: 1, size: 527761911808, free: 527268446208, space: "/dev/sdb1", scheduled: true}},
			pools:   []map[string]any{},
			disks:   []map[string]any{},
			scrubbing: FakeScrubbing{
				RunTimeOption: "run_all_time", Plan: strings.Repeat("1", 168), Order: []string{"/dev/sdb1"},
			},
			dedupe:        defaultDedupePlan,
			reclaim:       strings.Repeat("1", 168),
			reclaimOption: "run_all_time",
		}
	})
}

// volumeFS returns the file system of the volume at path, or false.
// Callers hold f.mu.
func (f *Fake) volumeFS(path string) (string, bool) {
	for _, v := range f.storageInfo().volumes {
		if v.path == path {
			return v.fsType, true
		}
	}

	return "", false
}

// storage serves the storage APIs. Callers hold f.mu.
func (f *Fake) storage(w http.ResponseWriter, key string, form url.Values) {
	s := f.storageInfo()

	listed := func() bool {
		offset, ok1 := jsonValue[int](form, "offset")
		limit, ok2 := jsonValue[int](form, "limit")

		return ok1 && ok2 && offset == 0 && limit == -1
	}

	switch key {
	case "SYNO.Core.Storage.Volume.list":
		location, _ := jsonValue[string](form, "location")
		if !listed() || location != "internal" {
			f.t.Errorf("dsmfake: %s without offset 0, limit -1 and location internal", key)
		}

		vols := []map[string]any{}
		for _, v := range s.volumes {
			vols = append(vols, volumeItem(v))
		}

		replyOK(w, map[string]any{"offset": 0, "total": len(vols), "volumes": vols})
	case "SYNO.Core.Storage.Pool.list":
		if !listed() {
			f.t.Errorf("dsmfake: %s without offset 0 and limit -1", key)
		}

		replyOK(w, map[string]any{"pools": s.pools})
	case "SYNO.Core.Storage.Disk.list":
		if !listed() {
			f.t.Errorf("dsmfake: %s without offset 0 and limit -1", key)
		}

		replyOK(w, map[string]any{"disks": s.disks})
	case "SYNO.Storage.CGI.Storage.load_info":
		vols := []map[string]any{}
		for _, v := range s.volumes {
			vols = append(vols, map[string]any{
				"data_scrubbing": map[string]any{"can_do_manual": true, "can_do_schedule": true, "reason": ""},
				"fs_type":        v.fsType, "id": "volume_" + strconv.Itoa(v.id), "is_scheduled": v.scheduled, "pool_path": v.pool,
				"space_path": v.space, "status": "normal", "vol_path": v.path,
			})
		}

		pools := []map[string]any{}
		for _, p := range s.scrubPools {
			pools = append(pools, map[string]any{
				"data_scrubbing": map[string]any{"can_do_manual": p.schedulable, "can_do_schedule": p.schedulable, "reason": ""},
				"id":             p.id, "is_scheduled": p.scheduled, "space_path": p.space, "status": "normal",
			})
		}

		replyOK(w, map[string]any{"disks": []any{}, "storagePools": pools, "volumes": vols})
	case "SYNO.Storage.CGI.Storage.get_schedule_plan":
		sc := s.scrubbing
		enabled := 0
		if sc.Enabled {
			enabled = 1
		}

		replyOK(w, map[string]any{"schedule": map[string]any{
			"interval": sc.Interval, "next_start_time": sc.NextStartTime, "run_time_option": sc.RunTimeOption, "sche_is_running": false,
			"sche_pool_order": slices.Clone(sc.Order), "schedule_enabled": enabled, "schedule_plan": sc.Plan, "start_time": sc.StartTime,
		}})
	case "SYNO.Storage.CGI.Storage.set_schedule_plan":
		f.setScrubbingPlan(w, s, form)
	case "SYNO.Storage.CGI.Storage.set_data_scrubbing_schedule":
		f.setScrubbingSpaces(w, s, form)
	case "SYNO.Storage.CGI.Storage.get_space_reclaim_schedule":
		replyOK(w, map[string]any{"delay_end_time": 0, "run_time_option": s.reclaimOption, "schedule_table": s.reclaim})
	case "SYNO.Storage.CGI.Storage.set_space_reclaim_schedule":
		plan, ok1 := jsonValue[string](form, "schedule_table")
		option, ok2 := jsonValue[string](form, "run_time_option")

		if !ok1 || !ok2 || !schedulePlan.MatchString(plan) || (option != "run_all_time" && option != "run_setting_time") {
			replyFail(w, 101)
			return
		}

		s.reclaim, s.reclaimOption = plan, option
		replyOK(w, nil)
	case "SYNO.Storage.CGI.BtrfsDedupe.get_schedule_plan":
		replyOK(w, map[string]any{"schedule_plan": s.dedupe})
	case "SYNO.Storage.CGI.BtrfsDedupe.set_schedule_plan":
		plan, ok := jsonValue[string](form, "schedule_plan")
		if !ok || !schedulePlan.MatchString(plan) {
			replyFail(w, 101)
			return
		}

		s.dedupe = plan
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// setScrubbingPlan serves set_schedule_plan as DSM 7.4.1 does: while the
// schedule is off, it keeps interval 0, start time 0 and run_all_time and
// ignores the plan sent; while on, it stores what it is sent, and plans the
// next run at the start time only for a new schedule. Callers hold f.mu.
func (f *Fake) setScrubbingPlan(w http.ResponseWriter, s *storageState, form url.Values) {
	newSchedule, ok1 := jsonValue[bool](form, "set_new_schedule")
	start, ok2 := jsonValue[int64](form, "start_time")
	plan, ok3 := jsonValue[string](form, "schedule_plan")
	interval, ok4 := jsonValue[int64](form, "interval")
	enabled, ok5 := jsonValue[int](form, "scheEnabled")
	option, ok6 := jsonValue[string](form, "runTimeOption")

	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !schedulePlan.MatchString(plan) || (enabled != 0 && enabled != 1) ||
		(option != "run_all_time" && option != "run_setting_time") || (enabled == 1 && (interval < 0 || interval > 4)) {
		replyFail(w, 101)
		return
	}

	sc := &s.scrubbing
	s.newSchedule = &newSchedule

	if enabled == 0 {
		sc.Enabled, sc.Interval, sc.StartTime, sc.NextStartTime, sc.RunTimeOption = false, 0, 0, 0, "run_all_time"
		replyOK(w, nil)

		return
	}

	sc.Enabled, sc.Plan, sc.Interval, sc.StartTime, sc.RunTimeOption = true, plan, interval, start, option
	if newSchedule {
		sc.NextStartTime = start
	}

	replyOK(w, nil)
}

// setScrubbingSpaces serves set_data_scrubbing_schedule: every schedulable
// space, each scheduled or not, and the scheduled ones in run order.
// Callers hold f.mu.
func (f *Fake) setScrubbingSpaces(w http.ResponseWriter, s *storageState, form url.Values) {
	type item struct {
		SpacePath string `json:"space_path"`
		Scheduled string `json:"scheduled"`
	}

	items, ok1 := jsonValue[[]item](form, "schedule_spaces")
	order, ok2 := jsonValue[string](form, "sche_pool_order")

	if !ok1 || !ok2 {
		replyFail(w, 101)
		return
	}

	// The spaces are the pools; on a DSM without pools, the volumes.
	known := map[string]*bool{}
	for _, v := range s.volumes {
		if len(s.scrubPools) == 0 {
			known[v.space] = &v.scheduled
		}
	}

	for _, p := range s.scrubPools {
		if p.schedulable {
			known[p.space] = &p.scheduled
		}
	}

	var scheduled []string

	sent := map[string]bool{}

	for _, it := range items {
		if known[it.SpacePath] == nil || sent[it.SpacePath] || (it.Scheduled != "1" && it.Scheduled != "0") {
			// DSM answers an unknown space with 117.
			replyFail(w, 117)
			return
		}

		sent[it.SpacePath] = true

		if it.Scheduled == "1" {
			scheduled = append(scheduled, it.SpacePath)
		}
	}

	if len(sent) != len(known) || strings.Join(scheduled, " ") != order {
		f.t.Errorf("dsmfake: set_data_scrubbing_schedule must list every space once, the scheduled ones first, in sche_pool_order")
		replyFail(w, 101)

		return
	}

	for space, on := range known {
		*on = slices.Contains(scheduled, space)
	}

	s.scrubbing.Order = scheduled
	if s.scrubbing.Order == nil {
		s.scrubbing.Order = []string{}

		// DSM applies an empty order, and answers 117 all the same while its
		// plan has no interval.
		if s.scrubbing.Interval == 0 {
			replyFail(w, 117)
			return
		}
	}

	replyOK(w, nil)
}

// volumeItem is v as Volume list reports it.
func volumeItem(v *fakeVolume) map[string]any {
	item := map[string]any{
		"atime_checked": false, "atime_opt": "relatime", "container": "internal", "crashed": false, "deduped": false,
		"description": "", "display_name": "Volume " + strconv.Itoa(v.id), "fs_type": v.fsType, "is_encrypted": false,
		"location": "internal", "pool_path": "", "raid_type": "basic", "readonly": false, "single_volume": true,
		"size_free_byte": strconv.FormatInt(v.free, 10), "size_total_byte": strconv.FormatInt(v.size, 10), "status": "normal",
		"volume_attribute": "generic", "volume_id": v.id, "volume_path": v.path, "volume_quota_status": "v2",
	}
	maps.Copy(item, v.attrs)

	return item
}

// AddPool adds a storage pool, an item of SYNO.Core.Storage.Pool list. The
// item shape is unrecorded: a virtual DSM has no pools.
func (f *Fake) AddPool(pool map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	s.pools = append(s.pools, maps.Clone(pool))
}

// AddDisk adds a drive, an item of SYNO.Core.Storage.Disk list. The item
// shape is unrecorded: a virtual DSM has no disks.
func (f *Fake) AddDisk(disk map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	s.disks = append(s.disks, maps.Clone(disk))
}

// AddVolume adds a volume that is its own storage space, schedulable for
// scrubbing.
func (f *Fake) AddVolume(path, fsType, space string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	s.volumes = append(s.volumes, &fakeVolume{path: path, fsType: fsType, id: len(s.volumes) + 1, size: 1 << 40, free: 1 << 39, space: space})
}

// AddScrubbingPool lists a storage pool in load_info, with its space path and
// the volumes on it, as a DSM with pools does; schedulable is whether DSM can
// scrub it on a schedule. Once there is a pool, Storage Manager offers pools
// only. The shape is assumed from DSM's UI code: a virtual DSM has no pools,
// so none was recorded.
func (f *Fake) AddScrubbingPool(space string, schedulable bool, volumes ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	p := &fakeScrubPool{id: "reuse_" + strconv.Itoa(len(s.scrubPools)+1), space: space, schedulable: schedulable}
	s.scrubPools = append(s.scrubPools, p)

	for _, v := range s.volumes {
		if slices.Contains(volumes, v.path) {
			v.pool = p.id
		}
	}
}

// LastNewSchedule returns the set_new_schedule the last set_schedule_plan
// sent, and whether one was sent.
func (f *Fake) LastNewSchedule() (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	if s.newSchedule == nil {
		return false, false
	}

	return *s.newSchedule, true
}

// Scrubbing returns the scrubbing schedule.
func (f *Fake) Scrubbing() FakeScrubbing {
	f.mu.Lock()
	defer f.mu.Unlock()

	sc := f.storageInfo().scrubbing
	sc.Order = slices.Clone(sc.Order)

	return sc
}

// SetScrubbing replaces the scrubbing schedule, as a change made in DSM.
func (f *Fake) SetScrubbing(sc FakeScrubbing) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	s.scrubbing = sc

	for _, v := range s.volumes {
		v.scheduled = slices.Contains(sc.Order, v.space)
	}

	for _, p := range s.scrubPools {
		p.scheduled = slices.Contains(sc.Order, p.space)
	}
}

// Reclaim returns the space reclamation plan and its run-time option.
func (f *Fake) Reclaim() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()

	return s.reclaim, s.reclaimOption
}

// SetReclaim replaces the space reclamation plan and its run-time option, as
// a change made in DSM.
func (f *Fake) SetReclaim(plan, option string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.storageInfo()
	s.reclaim, s.reclaimOption = plan, option
}

// DedupePlan returns the dedupe schedule plan.
func (f *Fake) DedupePlan() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.storageInfo().dedupe
}

// SetDedupePlan replaces the dedupe schedule plan, as a change made in DSM.
func (f *Fake) SetDedupePlan(plan string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.storageInfo().dedupe = plan
}

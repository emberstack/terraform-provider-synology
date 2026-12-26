package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Days are the days of a schedule plan, in DSM's order: Sunday first.
var Days = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

// Week is a schedule plan: for each day, Sunday first, the hours (0-23) a
// task may run.
type Week [7][24]bool

// ParseWeek reads a 168-character plan of "0" and "1" from a reply of m.
func ParseWeek(m client.Method, plan string) (Week, error) {
	var w Week

	if len(plan) != 7*24 {
		return w, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the schedule plan is not 168 characters"}
	}

	for i, ch := range plan {
		switch ch {
		case '1':
			w[i/24][i%24] = true
		case '0':
		default:
			return w, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the schedule plan holds a character other than 0 and 1"}
		}
	}

	return w, nil
}

// String is the plan as DSM takes it.
func (w Week) String() string {
	var b strings.Builder

	for _, day := range w {
		for _, on := range day {
			if on {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
	}

	return b.String()
}

// Intervals maps DSM's scrubbing interval values to months: the UI offers
// monthly (1), every 3 months (2), every 6 months (3) and yearly (4). DSM
// reports 0 for a schedule never set.
var Intervals = map[int64]int64{1: 1, 2: 3, 3: 6, 4: 12}

// IntervalFor returns DSM's interval value for months, or false.
func IntervalFor(months int64) (int64, bool) {
	for v, m := range Intervals {
		if m == months {
			return v, true
		}
	}

	return 0, false
}

// The run-time options of a scrubbing plan: limited to the plan's hours, or
// any time.
const (
	RunSettingTime = "run_setting_time"
	RunAllTime     = "run_all_time"
)

// Scrubbing is the data scrubbing schedule.
type Scrubbing struct {
	Enabled bool
	// Interval is DSM's interval value (Intervals); 0 when never set.
	Interval int64
	// StartTime is when the schedule starts counting, in epoch seconds; 0
	// when never set.
	StartTime int64
	// NextStartTime is the next run DSM plans, in epoch seconds; 0 when
	// none.
	NextStartTime int64
	// RunTimeOption is RunSettingTime or RunAllTime.
	RunTimeOption string
	// Hours are the hours scrubbing may run in with RunSettingTime.
	Hours Week
	// Order lists the space paths scheduled, in run order.
	Order []string
}

// Limited reports whether scrubbing runs only in the schedule's Hours.
func (s Scrubbing) Limited() bool {
	return s.RunTimeOption == RunSettingTime
}

// GetScrubbing reads the data scrubbing schedule. Every key it relies on must
// be there.
func GetScrubbing(ctx context.Context, c *client.Client) (Scrubbing, error) {
	var data struct {
		Schedule *struct {
			Interval      *int64   `json:"interval"`
			StartTime     *int64   `json:"start_time"`
			NextStartTime *int64   `json:"next_start_time"`
			Enabled       *int64   `json:"schedule_enabled"`
			RunTimeOption *string  `json:"run_time_option"`
			Plan          *string  `json:"schedule_plan"`
			Order         []string `json:"sche_pool_order"`
		} `json:"schedule"`
	}

	m := MethodScrubbingGet
	if err := c.Call(ctx, m, client.Params{}, &data); err != nil {
		return Scrubbing{}, err
	}

	s := data.Schedule
	if s == nil || s.Interval == nil || s.StartTime == nil || s.Enabled == nil || s.RunTimeOption == nil || s.Plan == nil || s.Order == nil {
		return Scrubbing{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the schedule lacks a key the provider reads"}
	}

	hours, err := ParseWeek(m, *s.Plan)
	if err != nil {
		return Scrubbing{}, err
	}

	out := Scrubbing{
		Enabled:       *s.Enabled == 1,
		Interval:      *s.Interval,
		StartTime:     *s.StartTime,
		RunTimeOption: *s.RunTimeOption,
		Hours:         hours,
		Order:         s.Order,
	}

	if s.NextStartTime != nil {
		out.NextStartTime = *s.NextStartTime
	}

	return out, nil
}

// ScrubbingPlan is what set_schedule_plan writes.
type ScrubbingPlan struct {
	// NewSchedule restarts the schedule from StartTime, if it is on after the
	// write.
	NewSchedule bool
	StartTime   int64
	// Hours are the hours scrubbing may run in with RunSettingTime.
	Hours    Week
	Interval int64
	Enabled  bool
	// RunTimeOption is RunSettingTime or RunAllTime.
	RunTimeOption string
}

// SetScrubbingPlan writes the scrubbing plan. Storage Manager restarts the
// schedule (NewSchedule) only when the schedule is on after the write.
func SetScrubbingPlan(ctx context.Context, c *client.Client, p ScrubbingPlan) error {
	enabled := 0
	if p.Enabled {
		enabled = 1
	}

	return c.Call(ctx, MethodScrubbingSet, client.Params{
		"set_new_schedule": p.NewSchedule && p.Enabled,
		"start_time":       p.StartTime,
		"schedule_plan":    p.Hours.String(),
		"interval":         p.Interval,
		"scheEnabled":      enabled,
		"runTimeOption":    p.RunTimeOption,
	}, nil)
}

// Space is a storage space DSM can scrub on a schedule: a storage pool, or,
// on a DSM without pools such as a virtual DSM, a volume that is its own
// space.
type Space struct {
	// Path is DSM's space path, such as /dev/sdb1 or /dev/vg1.
	Path string
	// Volumes are the volumes on the space, sorted.
	Volumes []string
}

// ScrubbingSpaces reads, from Storage Manager's load_info, the spaces DSM can
// scrub on a schedule, sorted by path. Storage Manager offers the storage
// pools it can schedule; only where load_info lists no pool at all, as on a
// virtual DSM, are the volumes the spaces.
func ScrubbingSpaces(ctx context.Context, c *client.Client) ([]Space, error) {
	m := MethodLoadInfo

	var top dsm.Object
	if err := c.Call(ctx, m, client.Params{}, &top); err != nil {
		return nil, err
	}

	volumes, err := dsm.DecodeArray(m, top["volumes"])
	if err != nil {
		return nil, err
	}

	pools, err := dsm.DecodeArray(m, top["storagePools"])
	if err != nil {
		return nil, err
	}

	var spaces []Space
	if len(pools) > 0 {
		spaces, err = poolSpaces(pools, volumes)
	} else {
		spaces, err = volumeSpaces(volumes)
	}

	if err != nil {
		return nil, err
	}

	slices.SortFunc(spaces, func(a, b Space) int { return strings.Compare(a.Path, b.Path) })

	return spaces, nil
}

// poolSpaces are the storage pools DSM can scrub on a schedule, each with the
// volumes on it: a volume names its pool's id in pool_path. No recording holds
// a pool; the keys are the ones DSM's UI code reads.
func poolSpaces(pools, volumes []dsm.Object) ([]Space, error) {
	onPool := map[string][]string{}

	for _, v := range volumes {
		pool, volume := v.String("pool_path"), v.String("vol_path")
		if pool != nil && *pool != "" && volume != nil {
			onPool[*pool] = append(onPool[*pool], *volume)
		}
	}

	spaces := make([]Space, 0, len(pools))

	for _, p := range pools {
		if !schedulable(p) {
			continue
		}

		path, err := spacePath(p)
		if err != nil {
			return nil, err
		}

		on := []string{}
		if id := p.String("id"); id != nil {
			on = append(on, onPool[*id]...)
		}

		slices.Sort(on)
		spaces = append(spaces, Space{Path: path, Volumes: on})
	}

	return spaces, nil
}

// volumeSpaces are the volumes DSM can scrub on a schedule, each its own
// space, as on a DSM without storage pools.
func volumeSpaces(volumes []dsm.Object) ([]Space, error) {
	spaces := make([]Space, 0, len(volumes))

	for _, v := range volumes {
		if !schedulable(v) {
			continue
		}

		path, err := spacePath(v)
		if err != nil {
			return nil, err
		}

		on := []string{}
		if volume := v.String("vol_path"); volume != nil {
			on = append(on, *volume)
		}

		spaces = append(spaces, Space{Path: path, Volumes: on})
	}

	return spaces, nil
}

// schedulable reports whether DSM can scrub o, a pool or a volume of
// load_info, on a schedule.
func schedulable(o dsm.Object) bool {
	var scrubbing dsm.Object
	if json.Unmarshal(o["data_scrubbing"], &scrubbing) != nil || scrubbing == nil {
		return false
	}

	can := scrubbing.Bool("can_do_schedule")

	return can != nil && *can
}

// spacePath is the space path of o, a schedulable pool or volume of load_info.
func spacePath(o dsm.Object) (string, error) {
	path := o.String("space_path")
	if path == nil || *path == "" {
		return "", &client.UnexpectedReplyError{API: MethodLoadInfo.API, Method: MethodLoadInfo.Name, What: "a schedulable space lacks its space_path"}
	}

	return *path, nil
}

// SetScrubbingSpaces puts the spaces in order, in run order, in the
// schedule, and takes every other space of all out of it. all are the spaces
// ScrubbingSpaces read.
func SetScrubbingSpaces(ctx context.Context, c *client.Client, all []Space, order []string) error {
	type item struct {
		SpacePath string `json:"space_path"`
		Scheduled string `json:"scheduled"`
	}

	items := make([]item, 0, len(all))

	for _, p := range order {
		items = append(items, item{SpacePath: p, Scheduled: "1"})
	}

	for _, s := range all {
		if !slices.Contains(order, s.Path) {
			items = append(items, item{SpacePath: s.Path, Scheduled: "0"})
		}
	}

	return c.Call(ctx, MethodScrubbingSpacesSet, client.Params{
		"schedule_spaces": items,
		"sche_pool_order": strings.Join(order, " "),
	}, nil)
}

// Reclaim is the space reclamation schedule: when DSM may free the space of
// deleted snapshots and files on Btrfs volumes.
type Reclaim struct {
	// RunTimeOption is RunSettingTime (only in Hours) or RunAllTime.
	RunTimeOption string
	Hours         Week
}

// GetReclaim reads the space reclamation schedule.
func GetReclaim(ctx context.Context, c *client.Client) (Reclaim, error) {
	var data struct {
		Option *string `json:"run_time_option"`
		Plan   *string `json:"schedule_table"`
	}

	m := MethodReclaimGet
	if err := c.Call(ctx, m, client.Params{}, &data); err != nil {
		return Reclaim{}, err
	}

	if data.Option == nil || data.Plan == nil {
		return Reclaim{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply lacks run_time_option or schedule_table"}
	}

	hours, err := ParseWeek(m, *data.Plan)
	if err != nil {
		return Reclaim{}, err
	}

	return Reclaim{RunTimeOption: *data.Option, Hours: hours}, nil
}

// SetReclaim writes the space reclamation schedule.
func SetReclaim(ctx context.Context, c *client.Client, r Reclaim) error {
	return c.Call(ctx, MethodReclaimSet, client.Params{"schedule_table": r.Hours.String(), "run_time_option": r.RunTimeOption}, nil)
}

// GetDedupe reads the deduplication schedule plan.
func GetDedupe(ctx context.Context, c *client.Client) (Week, error) {
	var data struct {
		Plan *string `json:"schedule_plan"`
	}

	if err := c.Call(ctx, MethodDedupeGet, client.Params{}, &data); err != nil {
		return Week{}, err
	}

	if data.Plan == nil {
		return Week{}, &client.UnexpectedReplyError{API: MethodDedupeGet.API, Method: MethodDedupeGet.Name, What: "the reply has no schedule_plan"}
	}

	return ParseWeek(MethodDedupeGet, *data.Plan)
}

// SetDedupe writes the deduplication schedule plan.
func SetDedupe(ctx context.Context, c *client.Client, w Week) error {
	return c.Call(ctx, MethodDedupeSet, client.Params{"schedule_plan": w.String()}, nil)
}

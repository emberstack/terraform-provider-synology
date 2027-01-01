package dsmfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
)

// Storage Manager's drive test tasks (SYNO.Storage.CGI.Smart.Scheduler). The
// fake starts without any. It answers as DSM 7.4.1 does: set writes the whole
// task and honours enabled, a name another test task has and an id the fake
// does not have answer 117, and a schedule on days of the week is stored with
// the day it was written as its date and repeat 0.

const (
	smartSchedulerAPI = "SYNO.Storage.CGI.Smart.Scheduler"

	// smartTestToday is the fake's date: what a new task's form starts from,
	// and what a schedule on days of the week is stored with.
	smartTestToday = "2027/1/1"

	smartTestEveryDay = "0,1,2,3,4,5,6"
)

type fakeSmartTest struct {
	id      int64
	name    string
	enabled bool
	// app is the app object of the last set, which DSM keeps whole.
	app      map[string]any
	schedule map[string]any
}

type smartTestState struct {
	tasks map[int64]*fakeSmartTest
}

// smartTests returns the test scheduler's state. Callers hold f.mu.
func (f *Fake) smartTests() *smartTestState {
	return familyState(f, "smarttest", func() *smartTestState {
		return &smartTestState{tasks: map[int64]*fakeSmartTest{}}
	})
}

// freeID is the lowest id no task has: DSM gives a new task the id of a
// deleted one.
func (s *smartTestState) freeID() int64 {
	for id := int64(1); ; id++ {
		if _, taken := s.tasks[id]; !taken {
			return id
		}
	}
}

func (s *smartTestState) named(name string) *fakeSmartTest {
	for _, t := range s.tasks {
		if t.name == name {
			return t
		}
	}

	return nil
}

// smartTest serves one method of the test scheduler. Callers hold f.mu.
func (f *Fake) smartTest(w http.ResponseWriter, method string, form url.Values) {
	s := f.smartTests()

	switch method {
	case "list":
		items := []map[string]any{}

		for _, id := range slices.Sorted(maps.Keys(s.tasks)) {
			t := s.tasks[id]
			basic := f.smartTestBasic(t)

			items = append(items, map[string]any{
				"action": basic["action"], "app": basic["app"], "app_args": basic["app_args"], "app_name": basic["app_name"],
				"can_run": true, "edit_app": "SYNO.SDS.TaskScheduler.EditDialog", "edit_form": "", "enabled": t.enabled, "id": t.id,
				"next_trigger_time": t.schedule["next_trigger_time"], "simple_edit_form": false, "task_name": t.name,
			})
		}

		replyOK(w, map[string]any{"items": items, "total": len(items)})
	case "get":
		id, ok := jsonValue[int64](form, "id")
		if !ok {
			f.t.Errorf("dsmfake: %s.get without an id", smartSchedulerAPI)
			replyFail(w, 117)

			return
		}

		if id == -1 {
			replyOK(w, map[string]any{"task": []any{f.newSmartTest(s)}})
			return
		}

		t, found := s.tasks[id]
		if !found {
			replyFail(w, 117)
			return
		}

		replyOK(w, map[string]any{"task": []any{map[string]any{"app": t.app, "basic": f.smartTestBasic(t), "schedule": t.schedule}}})
	case "set":
		f.setSmartTest(w, s, form)
	case "delete":
		ids, ok := jsonValue[[]int64](form, "tasks")
		if !ok || len(ids) == 0 {
			f.t.Errorf("dsmfake: %s.delete without a list of ids", smartSchedulerAPI)
			replyFail(w, 117)

			return
		}

		for _, id := range ids {
			if _, found := s.tasks[id]; !found {
				replyFail(w, 117)
				return
			}
		}

		for _, id := range ids {
			delete(s.tasks, id)
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// newSmartTest is what get answers for id -1: the values Storage Manager's
// form starts a new task from.
func (f *Fake) newSmartTest(s *smartTestState) map[string]any {
	return map[string]any{
		"app": map[string]any{"adv_test_range": "all", "test_range": "all", "test_style": "quick"},
		"basic": map[string]any{
			"action": "", "app": "", "app_args": "", "app_name": "", "can_edit_name": true, "can_edit_owner": true, "enabled": "on",
			"id": -1, "owner": "root", "owner_store": f.smartTestOwners(), "task_name": "Task " + strconv.Itoa(len(s.tasks)+1),
		},
		"schedule": smartTestSchedule(map[string]any{"date": smartTestToday, "date_type": 1, "repeat": 1, "week_name": smartTestEveryDay}),
	}
}

func (f *Fake) smartTestOwners() []map[string]any {
	return []map[string]any{{"display": "root"}, {"display": f.Username}}
}

// smartTestSchedule fills a schedule object with the keys DSM answers.
func smartTestSchedule(values map[string]any) map[string]any {
	out := map[string]any{
		"date": smartTestToday, "date_type": 0, "hour": 0, "last_work_hour": 0, "min": 0, "monthly_week": []any{}, "next_trigger_time": "",
		"repeat": 0, "repeat_hour": 0, "repeat_hour_store_config": nil, "repeat_min": 0, "repeat_min_store_config": nil, "week_name": smartTestEveryDay,
	}
	maps.Copy(out, values)

	return out
}

// smartTestBasic is the basic object of a task.
func (f *Fake) smartTestBasic(t *fakeSmartTest) map[string]any {
	args, _ := json.Marshal(t.app)

	enabled := "off"
	if t.enabled {
		enabled = "on"
	}

	return map[string]any{
		"action":   fmt.Sprintf("#disk_info:disk_smart_test_%v_%v#", t.app["test_style"], t.app["test_range"]),
		"app":      "SYNO.SDS.TaskScheduler.SMART",
		"app_args": string(args), "app_name": "#smart:smart_toolbar_smart_test#", "can_edit_name": true, "can_edit_owner": false,
		"enabled": enabled, "id": t.id, "owner": t.app["owner"], "owner_store": f.smartTestOwners(), "task_name": t.name,
	}
}

// setSmartTest serves set: a create for id "-1", otherwise a write of the
// whole task. It fails the test for a request Storage Manager's form would not
// send: what DSM does with one is unrecorded.
func (f *Fake) setSmartTest(w http.ResponseWriter, s *smartTestState, form url.Values) {
	basic, ok1 := jsonValue[map[string]any](form, "basic")
	app, ok2 := jsonValue[map[string]any](form, "app")
	sent, ok3 := jsonValue[map[string]any](form, "schedule")

	malformed := func(what string) {
		f.t.Errorf("dsmfake: %s.set %s", smartSchedulerAPI, what)
		replyFail(w, 117)
	}

	if !ok1 || !ok2 || !ok3 || !reflect.DeepEqual(basic, app) {
		malformed("without basic and app holding the same object, and schedule")
		return
	}

	idText, _ := app["id"].(string)
	name, _ := app["task_name"].(string)
	enabledText, _ := app["enabled"].(string)

	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || name == "" || (enabledText != "true" && enabledText != "false") {
		malformed("without an id as text, a task_name and enabled as true or false")
		return
	}

	for _, key := range []string{"test_type", "test_style", "test_range", "owner"} {
		if v, _ := app[key].(string); v == "" {
			malformed("without " + key)
			return
		}
	}

	schedule, what := storedSmartTestSchedule(sent)
	if what != "" {
		malformed(what)
		return
	}

	if other := s.named(name); other != nil && other.id != id {
		replyFailErrors(w, 117, map[string]any{"reason": "the task name is in use"})
		return
	}

	t := s.tasks[id]

	switch {
	case id == -1:
		t = &fakeSmartTest{id: s.freeID()}
		s.tasks[t.id] = t
	case t == nil:
		replyFail(w, 117)
		return
	}

	t.name, t.enabled, t.app, t.schedule = name, enabledText == "true", app, schedule

	replyOK(w, nil)
}

// storedSmartTestSchedule is the schedule DSM stores for the one set sent, or
// what is wrong with it.
func storedSmartTestSchedule(sent map[string]any) (map[string]any, string) {
	num := func(key string) (float64, bool) {
		v, ok := sent[key].(float64)
		return v, ok
	}

	stored := map[string]any{}

	for _, key := range []string{"date_type", "hour", "min", "repeat_hour", "repeat_min", "last_work_hour"} {
		v, ok := num(key)
		if !ok {
			return nil, "with a schedule without " + key
		}

		stored[key] = v
	}

	days, hasDays := sent["week_name"].(string)
	date, hasDate := sent["date"].(string)
	repeat, hasRepeat := num("repeat")

	switch stored["date_type"] {
	case float64(0):
		if !hasDays || days == "" {
			return nil, "with a weekly schedule without week_name"
		}

		// DSM stores the day of the write and no repeat, whatever it is sent.
		stored["week_name"], stored["date"], stored["repeat"] = days, smartTestToday, 0
	case float64(1):
		if !hasDate || !hasRepeat {
			return nil, "with a schedule on a date without date and repeat"
		}

		stored["date"], stored["repeat"] = date, repeat

		if hasDays {
			stored["week_name"] = days
		}
	default:
		return nil, "with a schedule of an unknown date_type"
	}

	return smartTestSchedule(stored), ""
}

// AddSmartTest adds a test task as Storage Manager makes one, on and weekly on
// Sunday at 00:00, and returns its id. style is "quick" or "extend".
func (f *Fake) AddSmartTest(name, style string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.smartTests()
	id := s.freeID()

	s.tasks[id] = &fakeSmartTest{
		id: id, name: name, enabled: true,
		app: map[string]any{
			"adv_test_range": "all", "enabled": "true", "id": "-1", "owner": "root", "task_name": name,
			"test_range": "all", "test_style": style, "test_type": "smart",
		},
		schedule: smartTestSchedule(map[string]any{"week_name": "0"}),
	}

	return id
}

// SmartTest returns the test task id as get answers it, flattened: the app
// object's keys, then name and enabled, then schedule. It returns nil for an
// id the fake does not have.
func (f *Fake) SmartTest(id int64) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	t, found := f.smartTests().tasks[id]
	if !found {
		return nil
	}

	out := maps.Clone(t.app)
	out["name"], out["enabled"], out["schedule"] = t.name, t.enabled, maps.Clone(t.schedule)

	return out
}

// SmartTestIDs returns the ids of the test tasks named name, ascending.
func (f *Fake) SmartTestIDs(name string) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []int64

	for id, t := range f.smartTests().tasks {
		if t.name == name {
			ids = append(ids, id)
		}
	}

	slices.Sort(ids)

	return ids
}

// RenameSmartTest renames the test task id, as a change in DSM's UI does.
func (f *Fake) RenameSmartTest(id int64, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t, found := f.smartTests().tasks[id]; found {
		t.name = name
		t.app["task_name"] = name
	}
}

// SetSmartTestApp changes keys of the app object of the test task id, such as
// test_type or test_range, as a change in DSM's UI does.
func (f *Fake) SetSmartTestApp(id int64, changes map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t, found := f.smartTests().tasks[id]; found {
		maps.Copy(t.app, changes)
	}
}

// SetSmartTestSchedule changes keys of the schedule of the test task id.
func (f *Fake) SetSmartTestSchedule(id int64, changes map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t, found := f.smartTests().tasks[id]; found {
		maps.Copy(t.schedule, changes)
	}
}

// SetSmartTestEnabled turns the test task id on or off, as the switch in
// Storage Manager's list does.
func (f *Fake) SetSmartTestEnabled(id int64, enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t, found := f.smartTests().tasks[id]; found {
		t.enabled = enabled
	}
}

// RemoveSmartTest deletes the test task id, as a delete in DSM's UI does.
func (f *Fake) RemoveSmartTest(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.smartTests().tasks, id)
}

package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Per-user and per-group quotas: SYNO.Core.Quota. get lists a row for every
// shared folder, grouped by volume; set merges the rows it is sent.

// Codes DSM answers SYNO.Core.Quota with.
const (
	// codeQuotaNotFound answers a missing user, group or shared folder.
	codeQuotaNotFound = 5401
)

func init() {
	register(map[string]API{
		"SYNO.Core.Quota": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		if key != "SYNO.Core.Quota.get" && key != "SYNO.Core.Quota.set" {
			return false
		}

		if key == "SYNO.Core.Quota.set" {
			defer quotaSetStarted(f, form)()
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		f.quota(w, method, form)

		return true
	})
}

type quotaState struct {
	// limits holds quotas in MB: "user" or "group", then principal, then
	// shared folder.
	limits map[string]map[string]map[string]int64
	// unlisted holds the shared folders get leaves out.
	unlisted map[string]bool
}

func newQuotaState() *quotaState {
	return &quotaState{limits: map[string]map[string]map[string]int64{"user": {}, "group": {}}, unlisted: map[string]bool{}}
}

func (f *Fake) quota(w http.ResponseWriter, method string, form url.Values) {
	key := "SYNO.Core.Quota." + method
	name := f.jsonString(key, "name", form)
	s := familyState(f, "quota", newQuotaState)

	kind, listKey := "user", "user_quota"
	if method == "get" && form.Get("subject_type") == `"group"` {
		kind, listKey = "group", "group_quota"
	}

	if method == "set" {
		_, user := form["user_quota"]
		_, group := form["group_quota"]

		switch {
		case user == group:
			f.t.Errorf("dsmfake: %s needs exactly one of user_quota and group_quota", key)
			replyFail(w, 101)

			return
		case group:
			kind, listKey = "group", "group_quota"
		}
	}

	principals := f.Users
	if kind == "group" {
		principals = f.Groups
	}

	known := false
	for _, p := range principals {
		if p["name"] == name {
			known = true
		}
	}

	if !known {
		replyFail(w, codeQuotaNotFound)
		return
	}

	if s.limits[kind][name] == nil {
		s.limits[kind][name] = map[string]int64{}
	}

	switch method {
	case "get":
		if form.Get("support_share_quota") != "true" {
			f.t.Errorf("dsmfake: %s without support_share_quota true", key)
		}

		byVolume := map[string][]map[string]any{}
		var order []string

		for _, sh := range f.Shares {
			vol, _ := sh["vol_path"].(string)
			shareName, _ := sh["name"].(string)
			desc, _ := sh["desc"].(string)

			if s.unlisted[shareName] {
				continue
			}

			row := map[string]any{"name": shareName, "description": desc, "quota": s.limits[kind][name][shareName]}
			if kind == "user" {
				row["group_limit"] = 0
				row["used"] = 0
			}

			if byVolume[vol] == nil {
				order = append(order, vol)
			}

			byVolume[vol] = append(byVolume[vol], row)
		}

		volumes := make([]map[string]any, 0, len(order))
		for _, vol := range order {
			volumes = append(volumes, map[string]any{
				"volume": vol, "quota_status": "v2", "deduped": false, "support_share_quota": true, "shares": byVolume[vol],
			})
		}

		replyOK(w, map[string]any{listKey: volumes})
	case "set":
		var rows []struct {
			Share *string `json:"share"`
			Quota *int64  `json:"quota"`
		}
		if err := json.Unmarshal([]byte(form.Get(listKey)), &rows); err != nil {
			f.t.Errorf("dsmfake: %s %s is not a JSON array of objects", key, listKey)
			replyFail(w, 101)

			return
		}

		for _, r := range rows {
			if r.Share == nil || r.Quota == nil {
				f.t.Errorf("dsmfake: %s row without share and quota", key)
				replyFail(w, 101)

				return
			}

			if f.shareNamed(*r.Share) == nil {
				replyFail(w, codeQuotaNotFound)
				return
			}
		}

		for _, r := range rows {
			s.limits[kind][name][*r.Share] = *r.Quota
		}

		replyOK(w, nil)
	}
}

// quotaFlight tracks the quota sets in flight per principal, under a lock of
// its own: a set waits outside f.mu, so a test sees two sets for one principal
// overlap.
type quotaFlight struct {
	mu    sync.Mutex
	delay time.Duration
	now   map[string]int
	most  map[string]int
}

// quotaFlightOf returns f's quotaFlight. The caller does not hold f.mu.
func (f *Fake) quotaFlightOf() *quotaFlight {
	f.mu.Lock()
	defer f.mu.Unlock()

	return familyState(f, "quota.flight", func() *quotaFlight {
		return &quotaFlight{now: map[string]int{}, most: map[string]int{}}
	})
}

// quotaSetStarted records a set for its principal, waits the delay
// SlowQuotaSets asked for, and returns the function that records its end.
func quotaSetStarted(f *Fake, form url.Values) func() {
	var name string
	_ = json.Unmarshal([]byte(form.Get("name")), &name)

	q := f.quotaFlightOf()

	q.mu.Lock()
	q.now[name]++
	q.most[name] = max(q.most[name], q.now[name])
	delay := q.delay
	q.mu.Unlock()

	time.Sleep(delay)

	return func() {
		q.mu.Lock()
		q.now[name]--
		q.mu.Unlock()
	}
}

// SlowQuotaSets makes every quota set take at least d, so sets sent at once
// overlap unless the provider serialises them.
func (f *Fake) SlowQuotaSets(d time.Duration) {
	q := f.quotaFlightOf()

	q.mu.Lock()
	q.delay = d
	q.mu.Unlock()
}

// QuotaSetOverlap returns the most quota sets for one principal that were in
// flight at once.
func (f *Fake) QuotaSetOverlap(name string) int {
	q := f.quotaFlightOf()

	q.mu.Lock()
	defer q.mu.Unlock()

	return q.most[name]
}

// UnlistQuotas leaves a shared folder out of the quotas DSM lists, as one on a
// volume without shared-folder quotas is.
func (f *Fake) UnlistQuotas(share string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "quota", newQuotaState).unlisted[share] = true
}

// SetQuota sets a quota in MB, as a change made in DSM. kind is "user" or
// "group".
func (f *Fake) SetQuota(kind, name, share string, limitMB int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := familyState(f, "quota", newQuotaState)
	if s.limits[kind][name] == nil {
		s.limits[kind][name] = map[string]int64{}
	}

	s.limits[kind][name][share] = limitMB
}

// Quota returns a quota in MB, 0 when none is set.
func (f *Fake) Quota(kind, name, share string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	return familyState(f, "quota", newQuotaState).limits[kind][name][share]
}

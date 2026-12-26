package dsmfake

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// iSCSI (SYNO.Core.ISCSI.LUN and SYNO.Core.ISCSI.Target). LUNs live on the
// fake's volumes; a deleted LUN is listed once more with status "deleting",
// as DSM lists one while it removes it, and is gone after that. Target ids are
// the lowest free number, so a new target may get a deleted one's id, as on
// DSM. The fake keeps CHAP passwords but never lists them. A deleted LUN also
// leaves the targets that present it, which is an assumption: no recording
// shows it. A request without a pinned recording of DSM's answer fails the
// test (see iscsiUnrecorded).

// Codes DSM answers SYNO.Core.ISCSI.* with.
const (
	codeISCSISizeRefused   = 18990502
	codeISCSILUNNotFound   = 18990531
	codeISCSILUNNameTaken  = 18990538
	codeISCSITargetRefused = 18990701
	codeISCSITargetMissing = 18990722
	codeISCSITargetTaken   = 18990744
	codeISCSIIQNTaken      = 18990745
)

// The bytes DSM keeps of a LUN's description and of a CHAP user name.
const (
	maxISCSIDescription = 127
	maxISCSICHAPUser    = 63
)

type fakeLUN struct {
	uuid, name, description, location, typ string
	size                                   int64
	deleting                               bool
	// held keeps a deleting LUN listed until RemoveISCSILUN.
	held bool
}

type fakeTarget struct {
	id                         int64
	name, iqn                  string
	authType                   int64
	user, password             string
	mutualUser, mutualPassword string
	luns                       []string
	sessions                   int
}

type iscsiState struct {
	luns    map[string]*fakeLUN
	targets map[int64]*fakeTarget
	nextLUN int
	// after holds what AfterISCSI queued, by api.method.
	after map[string]func()
}

func init() {
	register(map[string]API{
		"SYNO.Core.ISCSI.LUN":    {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.ISCSI.Target": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		switch {
		case strings.HasPrefix(key, "SYNO.Core.ISCSI.LUN."):
			defer f.enterSerial(iscsiLUNWrites, key, method != "list")()
			f.serveISCSI(key, func() { f.lun(w, method, form) })
		case strings.HasPrefix(key, "SYNO.Core.ISCSI.Target."):
			defer f.enterSerial(iscsiTargetWrites, key, method != "list")()
			f.serveISCSI(key, func() { f.target(w, method, form) })
		default:
			return false
		}

		return true
	})
}

// serveISCSI serves a request to key under f.mu, then runs what AfterISCSI
// queued for it.
func (f *Fake) serveISCSI(key string, serve func()) {
	f.mu.Lock()
	serve()

	after := f.iscsi().after
	change := after[key]
	delete(after, key)
	f.mu.Unlock()

	if change != nil {
		change()
	}
}

// AfterISCSI runs change once, right after the next request to api.method of
// this family is served and before the provider sees the reply, as someone
// working in SAN Manager at that moment would.
func (f *Fake) AfterISCSI(apiMethod string, change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.iscsi().after[apiMethod] = change
}

// iscsiUnrecorded fails the test on a request without a pinned recording of
// DSM's answer: the provider must not depend on one.
func (f *Fake) iscsiUnrecorded(w http.ResponseWriter, what string) {
	f.t.Errorf("dsmfake: %s; no recording of DSM's answer to that is pinned", what)
	replyFail(w, 101)
}

// The groups of LUN writes and of target writes, mapping included.
const (
	iscsiLUNWrites    = "iscsi luns"
	iscsiTargetWrites = "iscsi targets"
)

// CheckSerialISCSIWrites holds every LUN write and every target write,
// mapping included, a while and fails the test when another write of the
// same kind arrives meanwhile: the provider serialises each kind, as DSM
// hands out LUN and target ids by itself. Reads are not held up.
func (f *Fake) CheckSerialISCSIWrites() {
	f.checkSerialWrites(iscsiLUNWrites, &serialWrites{})
	f.checkSerialWrites(iscsiTargetWrites, &serialWrites{})
}

// iscsi returns the iSCSI state. Callers hold f.mu.
func (f *Fake) iscsi() *iscsiState {
	return familyState(f, "iscsi", func() *iscsiState {
		return &iscsiState{luns: map[string]*fakeLUN{}, targets: map[int64]*fakeTarget{}, after: map[string]func(){}}
	})
}

// mapped reports whether a target presents the LUN. Callers hold f.mu.
func (s *iscsiState) mapped(uuid string) bool {
	for _, t := range s.targets {
		if slices.Contains(t.luns, uuid) {
			return true
		}
	}

	return false
}

// unmapEverywhere takes the LUN from every target. Callers hold f.mu.
func (s *iscsiState) unmapEverywhere(uuid string) {
	for _, t := range s.targets {
		t.luns = slices.DeleteFunc(t.luns, func(u string) bool { return u == uuid })
	}
}

func (s *iscsiState) lunNamed(name string) *fakeLUN {
	for _, l := range s.luns {
		if l.name == name {
			return l
		}
	}

	return nil
}

// lun serves SYNO.Core.ISCSI.LUN. Callers hold f.mu.
func (f *Fake) lun(w http.ResponseWriter, method string, form url.Values) {
	s := f.iscsi()

	switch method {
	case "list":
		if types, ok := jsonValue[[]string](form, "types"); !ok || !slices.Contains(types, "BLUN") {
			f.t.Errorf("dsmfake: SYNO.Core.ISCSI.LUN.list without the LUN types")
		}

		luns := []map[string]any{}

		for _, uuid := range slices.Sorted(maps.Keys(s.luns)) {
			l := s.luns[uuid]
			status := "normal"

			if l.deleting {
				status = "deleting"

				// Listed once more while DSM deletes it, then gone.
				if !l.held {
					delete(s.luns, uuid)
				}
			}

			luns = append(luns, map[string]any{
				"allocated_size": 0, "block_size": 512, "description": l.description, "is_action_locked": false, "is_mapped": s.mapped(uuid),
				"location": l.location, "lun_id": 1, "name": l.name, "size": l.size, "status": status, "type": 263, "type_str": l.typ,
				"uuid": l.uuid,
			})
		}

		replyOK(w, map[string]any{"luns": luns})
	case "create":
		name, ok1 := jsonValue[string](form, "name")
		location, ok2 := jsonValue[string](form, "location")
		size, ok3 := jsonValue[int64](form, "size")
		typ, ok4 := jsonValue[string](form, "type")
		description, _ := jsonValue[string](form, "description")
		_, fsKnown := f.volumeFS(location)

		switch {
		case !ok1 || !ok2 || !ok3 || !ok4 || name == "" || size <= 0 || !fsKnown || !form.Has("dev_attribs"):
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.LUN.create with a missing parameter, no size or an unknown volume")
		case s.lunNamed(name) != nil:
			replyFail(w, codeISCSILUNNameTaken)
		case len(description) > maxISCSIDescription:
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.LUN.create with a description longer than DSM keeps")
		default:
			s.nextLUN++
			uuid := fmt.Sprintf("00000000-0000-4000-8000-%012d", s.nextLUN)
			s.luns[uuid] = &fakeLUN{uuid: uuid, name: name, description: description, location: location, typ: typ, size: size}
			replyOK(w, map[string]any{"lun_id": s.nextLUN, "uuid": uuid})
		}
	case "set":
		uuid, _ := jsonValue[string](form, "uuid")
		l := s.luns[uuid]

		if l == nil || l.deleting {
			replyFail(w, codeISCSILUNNotFound)
			return
		}

		if form.Has("new_size") {
			size, ok := jsonValue[int64](form, "new_size")
			if !ok || size < l.size {
				replyFail(w, codeISCSISizeRefused)
				return
			}

			l.size = size
		}

		if form.Has("description") {
			description, _ := jsonValue[string](form, "description")
			l.description = description[:min(len(description), maxISCSIDescription)]
		}

		replyOK(w, nil)
	case "delete":
		uuids, ok := jsonValue[[]string](form, "uuids")
		if !ok || len(uuids) == 0 {
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.LUN.delete without uuids")
			return
		}

		for _, uuid := range uuids {
			if l := s.luns[uuid]; l == nil || l.deleting {
				replyFail(w, codeISCSILUNNotFound)
				return
			}
		}

		for _, uuid := range uuids {
			s.luns[uuid].deleting = true
			s.unmapEverywhere(uuid)
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// targetFrom reads the target_id parameter, sent as a string. Callers hold
// f.mu.
func (s *iscsiState) targetFrom(form url.Values) *fakeTarget {
	raw, ok := jsonValue[string](form, "target_id")
	if !ok {
		return nil
	}

	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil
	}

	return s.targets[id]
}

// setCHAP applies the authentication fields a create or set carries.
func setCHAP(t *fakeTarget, form url.Values) bool {
	if form.Has("auth_type") {
		v, ok := jsonValue[int64](form, "auth_type")
		if !ok || v < 0 || v > 2 {
			return false
		}

		t.authType = v
	}

	for key, field := range map[string]*string{"user": &t.user, "password": &t.password, "mutual_user": &t.mutualUser, "mutual_password": &t.mutualPassword} {
		if form.Has(key) {
			*field, _ = jsonValue[string](form, key)
		}
	}

	// DSM cuts a longer user name.
	t.user, t.mutualUser = t.user[:min(len(t.user), maxISCSICHAPUser)], t.mutualUser[:min(len(t.mutualUser), maxISCSICHAPUser)]

	return true
}

// target serves SYNO.Core.ISCSI.Target. Callers hold f.mu.
func (f *Fake) target(w http.ResponseWriter, method string, form url.Values) {
	s := f.iscsi()

	switch method {
	case "list":
		targets := []map[string]any{}

		for _, id := range slices.Sorted(maps.Keys(s.targets)) {
			t := s.targets[id]

			mapped := []map[string]any{}
			for i, uuid := range t.luns {
				mapped = append(mapped, map[string]any{"lun_uuid": uuid, "mapping_index": i + 1})
			}

			sessions := []map[string]any{}
			for range t.sessions {
				sessions = append(sessions, map[string]any{})
			}

			targets = append(targets, map[string]any{
				"auth_type": t.authType, "connected_sessions": sessions, "iqn": t.iqn, "is_enabled": true, "mapped_luns": mapped,
				"mutual_user": t.mutualUser, "name": t.name, "status": "online", "target_id": t.id, "user": t.user,
			})
		}

		replyOK(w, map[string]any{"targets": targets})
	case "create":
		name, _ := jsonValue[string](form, "name")
		iqn, _ := jsonValue[string](form, "iqn")

		for _, t := range s.targets {
			switch {
			case t.name == name:
				replyFail(w, codeISCSITargetTaken)
				return
			case t.iqn == iqn && iqn != "":
				replyFail(w, codeISCSIIQNTaken)
				return
			}
		}

		t := &fakeTarget{name: name, iqn: iqn}

		switch {
		case name == "" || !setCHAP(t, form):
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.Target.create without a name or with a malformed auth_type")
			return
		case t.authType > 0 && t.password == "":
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.Target.create with CHAP and no password")
			return
		case iqn == "":
			replyFail(w, codeISCSITargetRefused)
			return
		}

		for t.id = 1; s.targets[t.id] != nil; t.id++ {
		}

		s.targets[t.id] = t
		replyOK(w, map[string]any{"target_id": t.id})
	case "set":
		t := s.targetFrom(form)
		if t == nil {
			replyFail(w, codeISCSITargetMissing)
			return
		}

		next := *t
		if form.Has("iqn") {
			next.iqn, _ = jsonValue[string](form, "iqn")
		}

		if next.iqn == "" || !setCHAP(&next, form) {
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.Target.set with an empty iqn or a malformed auth_type")
			return
		}

		*t = next
		replyOK(w, nil)
	case "delete":
		t := s.targetFrom(form)
		if t == nil {
			replyFail(w, codeISCSITargetMissing)
			return
		}

		if t.sessions > 0 {
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.Target.delete of a target with a connected initiator")
			return
		}

		delete(s.targets, t.id)
		replyOK(w, nil)
	case "map_lun", "unmap_lun":
		t := s.targetFrom(form)
		uuids, ok := jsonValue[[]string](form, "lun_uuids")

		switch {
		case t == nil:
			replyFail(w, codeISCSITargetMissing)
			return
		case !ok:
			f.iscsiUnrecorded(w, "SYNO.Core.ISCSI.Target."+method+" without lun_uuids")
			return
		}

		// DSM lets several targets present one LUN.
		for _, uuid := range uuids {
			if l := s.luns[uuid]; l == nil || l.deleting {
				replyFail(w, codeISCSILUNNotFound)
				return
			}
		}

		for _, uuid := range uuids {
			has := slices.Contains(t.luns, uuid)
			switch {
			case method == "map_lun" && !has:
				t.luns = append(t.luns, uuid)
			case method == "unmap_lun" && has:
				t.luns = slices.DeleteFunc(t.luns, func(u string) bool { return u == uuid })
			}
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// ISCSILUN is a LUN as a test sees it.
type ISCSILUN struct {
	UUID, Name, Description, Location, Type string
	Size                                    int64
	Mapped                                  bool
}

// FindISCSILUN returns the LUN named name, unless it is being deleted.
func (f *Fake) FindISCSILUN(name string) (ISCSILUN, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()

	l := s.lunNamed(name)
	if l == nil || l.deleting {
		return ISCSILUN{}, false
	}

	return ISCSILUN{UUID: l.uuid, Name: l.name, Description: l.description, Location: l.location, Type: l.typ, Size: l.size, Mapped: s.mapped(l.uuid)}, true
}

// AddISCSILUN adds a LUN, as one made in DSM, and returns its uuid.
func (f *Fake) AddISCSILUN(name, location, typ string, size int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()
	s.nextLUN++
	uuid := fmt.Sprintf("00000000-0000-4000-9000-%012d", s.nextLUN)
	s.luns[uuid] = &fakeLUN{uuid: uuid, name: name, location: location, typ: typ, size: size}

	return uuid
}

// ReplaceISCSILUN gives the LUN named name a new uuid, as if it were deleted
// and created again outside Terraform.
func (f *Fake) ReplaceISCSILUN(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()
	if l := s.lunNamed(name); l != nil {
		delete(s.luns, l.uuid)
		s.nextLUN++
		l.uuid = fmt.Sprintf("00000000-0000-4000-a000-%012d", s.nextLUN)
		s.luns[l.uuid] = l
	}
}

// StartDeletingISCSILUN puts the LUN named name in the state DSM lists a LUN
// in while it deletes it, until RemoveISCSILUN ends that.
func (f *Fake) StartDeletingISCSILUN(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()
	if l := s.lunNamed(name); l != nil {
		l.deleting, l.held = true, true
		s.unmapEverywhere(l.uuid)
	}
}

// RemoveISCSILUN deletes the LUN named name outside Terraform, at once.
func (f *Fake) RemoveISCSILUN(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()
	if l := s.lunNamed(name); l != nil {
		delete(s.luns, l.uuid)
		s.unmapEverywhere(l.uuid)
	}
}

// ISCSITarget is a target as a test sees it, without passwords.
type ISCSITarget struct {
	ID                     int64
	Name, IQN              string
	AuthType               int64
	User, MutualUser       string
	HasPassword, HasMutual bool
	LUNs                   []string
}

func (s *iscsiState) targetNamed(name string) *fakeTarget {
	for _, t := range s.targets {
		if t.name == name {
			return t
		}
	}

	return nil
}

// FindISCSITarget returns the target named name.
func (f *Fake) FindISCSITarget(name string) (ISCSITarget, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	t := f.iscsi().targetNamed(name)
	if t == nil {
		return ISCSITarget{}, false
	}

	luns := slices.Clone(t.luns)
	slices.Sort(luns)

	return ISCSITarget{
		ID: t.id, Name: t.name, IQN: t.iqn, AuthType: t.authType, User: t.user, MutualUser: t.mutualUser,
		HasPassword: t.password != "", HasMutual: t.mutualPassword != "", LUNs: luns,
	}, true
}

// ISCSITargetPassword reports whether the target named name holds password
// as its CHAP password (mutual=false) or its mutual CHAP password. It
// compares and never returns the password.
func (f *Fake) ISCSITargetPassword(name, password string, mutual bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	t := f.iscsi().targetNamed(name)
	if t == nil {
		return false
	}

	if mutual {
		return t.mutualPassword == password
	}

	return t.password == password
}

// AddISCSITarget adds a target, as one made in DSM, and returns its id.
func (f *Fake) AddISCSITarget(name, iqn string, luns ...string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()
	t := &fakeTarget{name: name, iqn: iqn, luns: luns}

	for t.id = 1; s.targets[t.id] != nil; t.id++ {
	}

	s.targets[t.id] = t

	return t.id
}

// ReplaceISCSITarget gives the target named name a new id, as if it were
// deleted and another created in its place.
func (f *Fake) ReplaceISCSITarget(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()
	if t := s.targetNamed(name); t != nil {
		delete(s.targets, t.id)

		id := t.id + 1
		for s.targets[id] != nil {
			id++
		}

		t.id = id
		s.targets[id] = t
	}
}

// RemoveISCSITarget deletes the target named name outside Terraform.
func (f *Fake) RemoveISCSITarget(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.iscsi()
	if t := s.targetNamed(name); t != nil {
		delete(s.targets, t.id)
	}
}

// MapISCSILUN makes the target named target present the LUN, as a change made
// in DSM.
func (f *Fake) MapISCSILUN(target, uuid string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.iscsi().targetNamed(target); t != nil && !slices.Contains(t.luns, uuid) {
		t.luns = append(t.luns, uuid)
	}
}

// SetISCSITargetAuth sets the authentication of the target named name, as a
// change made in DSM: authType is DSM's auth_type, 0, 1 or 2. The passwords it
// holds stay.
func (f *Fake) SetISCSITargetAuth(name string, authType int64, user, mutualUser string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.iscsi().targetNamed(name); t != nil {
		t.authType, t.user, t.mutualUser = authType, user, mutualUser
	}
}

// SetISCSITargetSessions sets how many initiators are connected to the
// target named name. The shape of a session is unrecorded; the provider only
// counts them.
func (f *Fake) SetISCSITargetSessions(name string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t := f.iscsi().targetNamed(name); t != nil {
		t.sessions = n
	}
}

package dsmfake

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Package Center (SYNO.Core.Package and its sub-APIs). The catalogue holds a
// few packages, among them PDFViewer, which conflicts with DocumentViewer;
// Contacts, which needs two packages that are not installed; a paid package,
// one that needs the installation wizard, one with a licence agreement and a
// system package, which DSM installs with DSM itself, off every volume,
// whatever volume the install names. File Station (a system package), Text
// Editor and Container Manager are installed. An install answers a task, which finishes on its first status
// poll or package list, as a small package does; HoldInstall makes it take
// longer.

// Codes DSM answers Package Center with.
const (
	codePkgNoVolume     = 4502
	codePkgInstalled    = 4544
	codePkgNotInstalled = 4545
	codePkgStartFailed  = 4580
	codePkgStopFailed   = 4581
)

// pkgAPIs are the Package Center APIs the fake serves.
var pkgAPIs = []string{
	"SYNO.Core.Package", "SYNO.Core.Package.Server", "SYNO.Core.Package.Installation", "SYNO.Core.Package.Control",
	"SYNO.Core.Package.Uninstallation", "SYNO.Core.Package.Eula", "SYNO.Core.Package.Setting",
}

// pkgSettable are the Package Center settings the provider writes.
var pkgSettable = map[string]bool{"enable_dsm": true, "enable_autoupdate": true, "autoupdateall": true, "autoupdateimportant": true}

// countKeys counts the keys of m among keys.
func countKeys(m map[string]any, keys ...string) int {
	n := 0

	for _, k := range keys {
		if _, ok := m[k]; ok {
			n++
		}
	}

	return n
}

type fakePackage struct {
	id, name, version, status, installType, path, dsmApps string
	startable, ctlUninstall, uninstallPages               bool
	deps                                                  []string
	// leaving marks a package being uninstalled in Package Center, which the
	// list still shows for the next lists reads.
	leaving bool
	lists   int
}

type fakeTask struct {
	pkg, volume  string
	run          bool
	keep, broken bool
	// fail is the error code the task finishes with; 0 succeeds.
	fail int
	// hold is how many status polls and package lists still find the task
	// unfinished.
	hold     int
	finished bool
}

type pkgState struct {
	installed map[string]*fakePackage
	catalogue []map[string]any
	eulas     map[string][2]string
	tasks     map[string]*fakeTask
	// refuse are install codes DSM answers inside a success reply; fail are
	// codes an install task finishes with.
	refuse, fail map[string]int
	// keep and broken make the next install of a package finish with it
	// installed although the task failed, or installed but broken.
	keep, broken map[string]bool
	// started makes the next install of a package start it whatever
	// installrunpackage asked.
	started map[string]bool
	// hold is how many polls the next install task of a package stays
	// unfinished for.
	hold map[string]int
	// version overrides the version the next install of a package puts on.
	version map[string]string
	volumes []string
	// busy makes Package Center report another operation; busyChecks does for
	// that many more checks.
	busy       bool
	busyChecks int
	settings   map[string]any
	nextTask   int
}

func catalogueEntry(id, dname, version string, extra map[string]any) map[string]any {
	e := map[string]any{
		"beta": false, "breakpkgs": nil, "conflictpkgs": nil, "deppkgs": nil, "depsers": "", "dname": dname, "id": id,
		"link": "https://dsm.test/download/" + id + ".spk", "md5": "00000000000000000000000000000000", "package": id, "price": nil,
		"qinst": true, "qstart": true, "qupgrade": true, "replacepkgs": nil, "size": 768989, "source": "syno", "start": true,
		"type": 0, "version": version,
	}
	maps.Copy(e, extra)

	return e
}

func init() {
	apis := map[string]API{}
	for _, name := range pkgAPIs {
		apis[name] = API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"}
	}

	for _, name := range []string{"SYNO.Core.Package", "SYNO.Core.Package.Server", "SYNO.Core.Package.Installation", "SYNO.Core.Package.Eula"} {
		apis[name] = API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"}
	}

	register(apis, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if !slices.Contains(pkgAPIs, api) {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		f.pkgCenter(w, api, method, form)

		return true
	})
}

// packages returns the Package Center state. Callers hold f.mu.
func (f *Fake) packages() *pkgState {
	return familyState(f, "pkgcenter", func() *pkgState {
		s := &pkgState{
			installed: map[string]*fakePackage{},
			eulas:     map[string][2]string{},
			tasks:     map[string]*fakeTask{},
			refuse:    map[string]int{},
			fail:      map[string]int{},
			keep:      map[string]bool{},
			broken:    map[string]bool{},
			started:   map[string]bool{},
			hold:      map[string]int{},
			version:   map[string]string{},
			volumes:   []string{"/volume1"},
			settings: map[string]any{
				"autoupdateall": false, "autoupdateimportant": true, "enable_autoupdate": false, "enable_dsm": true, "enable_email": false,
				"mailset": false, "show_disable_autoupdate": true, "trust_level": 0, "update_channel": true,
			},
			catalogue: []map[string]any{
				catalogueEntry("PDFViewer", "PDF Viewer", "1.3.1-1233", map[string]any{"conflictpkgs": map[string]any{"DocumentViewer": ""}}),
				catalogueEntry("DocumentViewer", "Document Viewer", "1.5.0-1306", map[string]any{
					"conflictpkgs": map[string]any{"PDFViewer": ""}, "deppkgs": map[string]any{"ContainerManager": map[string]any{">=": "20.10.23-1398"}},
				}),
				catalogueEntry("Contacts", "Synology Contacts", "1.0.11-20661", map[string]any{
					"deppkgs": map[string]any{"Node.js_v22": "", "SynologyApplicationService": map[string]any{">=": "1.8.0-20663"}},
				}),
				catalogueEntry("Node.js_v22", "Node.js v22", "22.0.0-0001", nil),
				catalogueEntry("SynologyApplicationService", "Synology Application Service", "1.8.0-20663", nil),
				catalogueEntry("TextEditor", "Text Editor", "1.2.6-0260", nil),
				catalogueEntry("ContainerManager", "Container Manager", "24.0.2-1707", nil),
				catalogueEntry("PaidPackage", "Paid Package", "1.0.0-0001", map[string]any{"type": 2}),
				catalogueEntry("WizardPackage", "Wizard Package", "1.0.0-0001", map[string]any{"qinst": false}),
				catalogueEntry("EulaPackage", "Licensed Package", "1.0.0-0001", nil),
				catalogueEntry("OtherSource", "Other Source Package", "1.0.0-0001", map[string]any{"source": "other"}),
				catalogueEntry("Orphan", "Orphan Package", "1.0.0-0001", map[string]any{"deppkgs": map[string]any{"Withdrawn": ""}}),
				catalogueEntry("SystemPackage", "System Package", "1.0.0-0001", map[string]any{"install_type": "system"}),
			},
		}

		s.eulas["EulaPackage"] = [2]string{"Licence text.", "0123456789abcdef"}

		for _, p := range []*fakePackage{
			{id: "FileStation", name: "File Station", version: "1.4.4-2221", status: "running", installType: "system", path: "/usr/local/packages/@appstore/FileStation", dsmApps: "SYNO.SDS.App.FileStation3.Instance"},
			{id: "TextEditor", name: "Text Editor", version: "1.2.6-0260", status: "running", path: "/volume1/@appstore/TextEditor", startable: true, ctlUninstall: true, dsmApps: "SYNO.TextEditor.Application"},
			{id: "ContainerManager", name: "Container Manager", version: "24.0.2-1707", status: "running", path: "/volume1/@appstore/ContainerManager", startable: true, ctlUninstall: true, uninstallPages: true, dsmApps: "SYNO.SDS.ContainerManager.Application "},
		} {
			s.installed[p.id] = p
		}

		return s
	})
}

func (s *pkgState) entry(id string) map[string]any {
	for _, e := range s.catalogue {
		if e["id"] == id {
			return e
		}
	}

	return nil
}

func keysOfAny(v any) []string {
	m, _ := v.(map[string]any)
	return slices.Sorted(maps.Keys(m))
}

func pkgReply(p *fakePackage) map[string]any {
	return map[string]any{
		"id": p.id, "name": p.name, "version": p.version, "timestamp": int64(1796498985644),
		"additional": map[string]any{
			"autoupdate": false, "autoupdate_important": false, "beta": false, "ctl_uninstall": p.ctlUninstall, "dsm_apps": p.dsmApps,
			"install_type": p.installType, "installed_info": map[string]any{"is_brick": false, "is_broken": p.status == "broken", "path": p.path},
			"is_uninstall_pages": p.uninstallPages, "startable": p.startable, "status": p.status, "status_code": 0,
			"status_description": "retrieve from status script", "status_origin": p.status,
		},
	}
}

// volumeList is the volume_list DSM answers. Callers hold f.mu.
func (s *pkgState) volumeList() []any {
	out := make([]any, 0, len(s.volumes))
	for _, v := range s.volumes {
		out = append(out, map[string]any{
			"desc": "", "display": "Volume", "mount_point": v, "size_free": "527260602368", "size_total": "527761911808", "vol_desc": "",
			"volume_features": []any{},
		})
	}

	return out
}

// pkgCenter serves Package Center. Callers hold f.mu.
func (f *Fake) pkgCenter(w http.ResponseWriter, api, method string, form url.Values) {
	s := f.packages()
	message := map[string]any{"message": "", "worker_message": []any{}}

	switch api + "." + method {
	case "SYNO.Core.Package.list":
		// DSM finishes a small install by itself, whether or not anyone
		// follows its task.
		for _, task := range s.tasks {
			s.poll(task)
		}

		list := make([]map[string]any, 0, len(s.installed))
		for _, id := range slices.Sorted(maps.Keys(s.installed)) {
			p := s.installed[id]

			if p.leaving {
				if p.lists == 0 {
					delete(s.installed, id)
					continue
				}

				p.lists--
			}

			list = append(list, pkgReply(p))
		}

		replyOK(w, map[string]any{"packages": list, "total": len(list)})
	case "SYNO.Core.Package.get_queue":
		ops, ok := jsonValue[[]map[string]any](form, "operations")
		if !ok || len(ops) != 1 {
			replyFail(w, 101)
			return
		}

		id, _ := ops[0]["pkg"].(string)
		op, _ := ops[0]["operation"].(string)

		steps := []map[string]any{}
		step := func(pkg string) {
			steps = append(steps, map[string]any{"beta": false, "operation": op, "pkg": pkg, "version": ""})
		}

		// Stopping or uninstalling a package stops or uninstalls the ones
		// that depend on it first; starting one starts its dependencies.
		for _, other := range slices.Sorted(maps.Keys(s.installed)) {
			q := s.installed[other]
			switch {
			case op != "start" && slices.Contains(q.deps, id) && (op == "uninstall" || q.status == "running"):
				step(other)
			case op == "start" && s.installed[id] != nil && slices.Contains(s.installed[id].deps, other) && q.status != "running":
				step(other)
			}
		}

		step(id)
		replyOK(w, map[string]any{"steps": steps})
	case "SYNO.Core.Package.feasibility_check":
		if _, ok := jsonValue[[]string](form, "packages"); !ok || form.Get("type") == "" {
			replyFail(w, 101)
			return
		}

		replyOK(w, nil)
	case "SYNO.Core.Package.Server.list":
		replyOK(w, map[string]any{"packages": s.catalogue, "beta_packages": []any{}, "categories": []any{}, "banners": []any{}})
	case "SYNO.Core.Package.Installation.get_queue":
		f.installQueue(w, s, form)
	case "SYNO.Core.Package.Installation.check":
		if _, ok := jsonValue[string](form, "id"); !ok {
			replyFail(w, 101)
			return
		}

		f.readHooks("SYNO.Core.Package.Installation.check")

		busy := s.busy
		if s.busyChecks > 0 {
			s.busyChecks--
			busy = true
		}

		for _, task := range s.tasks {
			busy = busy || !task.finished
		}

		replyOK(w, map[string]any{"is_occupied": busy, "volume_count": len(s.volumes), "volume_list": s.volumeList()})
	case "SYNO.Core.Package.Installation.install":
		f.installPackage(w, s, form)
	case "SYNO.Core.Package.Installation.status":
		id, _ := jsonValue[string](form, "task_id")
		task := s.tasks[id]

		if task == nil {
			replyOK(w, map[string]any{"finished": true})
			return
		}

		s.poll(task)

		if !task.finished {
			replyOK(w, map[string]any{"finished": false, "taskid": id, "id": task.pkg, "progress": 0.5, "installing": true})
			return
		}

		reply := map[string]any{"finished": true, "success": task.fail == 0, "taskid": id, "id": task.pkg, "progress": 1, "installing": false}
		if task.fail != 0 {
			reply["error"] = map[string]any{"code": task.fail}
		}

		replyOK(w, reply)
	case "SYNO.Core.Package.Control.start", "SYNO.Core.Package.Control.stop":
		id, _ := jsonValue[string](form, "id")

		p := s.installed[id]
		switch {
		case p == nil:
			replyFail(w, codePkgNotInstalled)
		case !p.startable && method == "start":
			replyFail(w, codePkgStartFailed)
		case !p.startable:
			replyFail(w, codePkgStopFailed)
		default:
			p.status = map[string]string{"start": "running", "stop": "stop"}[method]
			replyOK(w, message)
		}
	case "SYNO.Core.Package.Uninstallation.uninstall":
		id, _ := jsonValue[string](form, "id")
		if _, ok := jsonValue[string](form, "dsm_apps"); !ok {
			replyFail(w, 101)
			return
		}

		delete(s.installed, id)
		replyOK(w, message)
	case "SYNO.Core.Package.Eula.check":
		id, _ := jsonValue[string](form, "package")

		if e, ok := s.eulas[id]; ok {
			replyOK(w, map[string]any{"has_eula": true, "content": e[0], "content_hash": e[1]})
			return
		}

		replyOK(w, map[string]any{"has_eula": false})
	case "SYNO.Core.Package.Setting.get":
		reply := maps.Clone(s.settings)
		reply["volume_count"], reply["volume_list"], reply["volume_status"] = len(s.volumes), s.volumeList(), "unknown"
		replyOK(w, reply)
	case "SYNO.Core.Package.Setting.set":
		sent := map[string]any{}

		for key := range form {
			if key == "api" || key == "version" || key == "method" || key == "_sid" {
				continue
			}

			// The update channel, email notifications, per-package
			// update choices and what DSM computes are never written.
			if !pkgSettable[key] {
				f.neverSent("SYNO.Core.Package.Setting.set with %q, which the provider never sends", key)
				replyFail(w, 101)

				return
			}

			v, ok := jsonValue[bool](form, key)
			if !ok {
				replyFail(w, 101)
				return
			}

			sent[key] = v
		}

		// A policy is sent as Package Center's Auto-update tab sends it:
		// its three keys together.
		if n := countKeys(sent, "enable_autoupdate", "autoupdateall", "autoupdateimportant"); n != 0 && n != 3 {
			f.t.Errorf("dsmfake: SYNO.Core.Package.Setting.set with %d of the three automatic-update keys", n)
			replyFail(w, 101)

			return
		}

		// Turning automatic updates off, DSM keeps autoupdateimportant as it
		// was.
		if sent["enable_autoupdate"] == false {
			delete(sent, "autoupdateimportant")
		}

		maps.Copy(s.settings, sent)

		replyOK(w, map[string]any{"enable_dsm": s.settings["enable_dsm"], "enable_email": s.settings["enable_email"], "update_channel": "stable"})
	default:
		replyFail(w, 103)
	}
}

// installQueue answers what installing a package takes: its dependencies
// that are not installed, then the package. Callers hold f.mu.
func (f *Fake) installQueue(w http.ResponseWriter, s *pkgState, form url.Values) {
	pkgs, ok := jsonValue[[]map[string]any](form, "pkgs")
	if !ok || len(pkgs) != 1 {
		replyFail(w, 101)
		return
	}

	id, _ := pkgs[0]["pkg"].(string)
	reply := map[string]any{
		"queue": []any{}, "non_exist_pkgs": []any{}, "conflicted_pkgs": []any{}, "broken_pkgs": []any{}, "paused_pkgs": []any{},
		"cause_pausing_pkgs": []any{}, "replaced_pkgs": []any{},
	}

	e := s.entry(id)
	if e == nil {
		reply["non_exist_pkgs"] = []any{id}
		replyOK(w, reply)

		return
	}

	var queue, conflicts, missing []any

	for _, dep := range keysOfAny(e["deppkgs"]) {
		switch {
		case s.installed[dep] != nil:
		case s.entry(dep) == nil:
			missing = append(missing, dep)
		default:
			queue = append(queue, map[string]any{"beta": false, "pkg": dep, "volume": ""})
		}
	}

	if missing != nil {
		reply["non_exist_pkgs"] = missing
	}

	queue = append(queue, map[string]any{"beta": false, "pkg": id, "volume": ""})

	for _, other := range keysOfAny(e["conflictpkgs"]) {
		if s.installed[other] != nil {
			conflicts = append(conflicts, id+"::"+other)
		}
	}

	reply["queue"] = queue
	if conflicts != nil {
		reply["conflicted_pkgs"] = conflicts
	}

	replyOK(w, reply)
}

// installPackage starts an install task. Callers hold f.mu.
func (f *Fake) installPackage(w http.ResponseWriter, s *pkgState, form url.Values) {
	id, ok1 := jsonValue[string](form, "name")
	volume, ok2 := jsonValue[string](form, "volume_path")
	run, ok3 := jsonValue[bool](form, "installrunpackage")
	quick, ok4 := jsonValue[bool](form, "blqinst")
	_, ok5 := jsonValue[bool](form, "is_syno")
	_, ok6 := jsonValue[bool](form, "beta")

	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !quick {
		f.t.Errorf("dsmfake: SYNO.Core.Package.Installation.install needs name, volume_path, installrunpackage, is_syno, beta and blqinst true as JSON")
		replyFail(w, 101)

		return
	}

	if code := s.refuse[id]; code != 0 {
		delete(s.refuse, id)
		replyOK(w, map[string]any{"progress": -1, "code": code})

		return
	}

	switch {
	case s.entry(id) == nil:
		replyFail(w, codePkgNotInstalled)
		return
	case s.installed[id] != nil:
		replyFail(w, codePkgInstalled)
		return
	case !slices.Contains(s.volumes, volume):
		replyOK(w, map[string]any{"progress": -1, "code": codePkgNoVolume})
		return
	}

	p := s.fromCatalogue(id, volume, "installing")
	if v, ok := s.version[id]; ok {
		p.version = v
		delete(s.version, id)
	}

	s.installed[id] = p

	s.nextTask++
	task := fmt.Sprintf("@SYNOPKG_DOWNLOAD_%s_%d", id, s.nextTask)
	s.tasks[task] = &fakeTask{
		pkg: id, volume: volume, run: run || s.started[id], fail: s.fail[id], keep: s.keep[id], broken: s.broken[id], hold: s.hold[id],
	}
	delete(s.started, id)
	delete(s.hold, id)
	delete(s.fail, id)
	delete(s.keep, id)
	delete(s.broken, id)

	replyOK(w, map[string]any{"progress": 0, "taskid": task})
}

// fromCatalogue returns the catalogue's package id installed on volume, with
// status; a system package goes where DSM puts File Station instead. Callers
// hold f.mu.
func (s *pkgState) fromCatalogue(id, volume, status string) *fakePackage {
	e := s.entry(id)
	dname, _ := e["dname"].(string)
	version, _ := e["version"].(string)
	installType, _ := e["install_type"].(string)

	root := volume
	if installType == "system" {
		root = "/usr/local/packages"
	}

	return &fakePackage{
		id: id, name: dname, version: version, status: status, installType: installType, path: root + "/@appstore/" + id, startable: true,
		ctlUninstall: true, dsmApps: "SYNO.SDS." + id + ".Application", deps: keysOfAny(e["deppkgs"]),
	}
}

// poll moves an install task on: it finishes unless it is held. Callers hold
// f.mu.
func (s *pkgState) poll(task *fakeTask) {
	switch {
	case task.finished:
	case task.hold > 0:
		task.hold--
	default:
		task.finished = true
		s.finishInstall(task)
	}
}

// finishInstall ends an install task. Callers hold f.mu.
func (s *pkgState) finishInstall(task *fakeTask) {
	p := s.installed[task.pkg]
	if p == nil {
		return
	}

	switch {
	case task.broken:
		p.status = "broken"
	case task.fail != 0 && task.keep:
		p.status = "running"
	case task.fail != 0:
		delete(s.installed, task.pkg)
	case task.run:
		p.status = "running"
	default:
		p.status = "stop"
	}
}

// InstallPackage installs a catalogue package as someone working in DSM
// would, with status running or stop.
func (f *Fake) InstallPackage(id, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.packages()
	s.installed[id] = s.fromCatalogue(id, "/volume1", status)
}

// InstallPackageOnRead installs a catalogue package, as InstallPackage does,
// right before the nth install check from now answers.
func (f *Fake) InstallPackageOnRead(nth int, id, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead("SYNO.Core.Package.Installation.check", nth, func() {
		s := f.packages()
		s.installed[id] = s.fromCatalogue(id, "/volume1", status)
	})
}

// RemovePackage uninstalls a package outside Terraform.
func (f *Fake) RemovePackage(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.packages().installed, id)
}

// UninstallSlowly makes an installed package read uninstalling for the next
// lists package lists and then disappear, as when someone uninstalls it in
// Package Center.
func (f *Fake) UninstallSlowly(id string, lists int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if p := f.packages().installed[id]; p != nil {
		p.status, p.leaving, p.lists = "uninstalling", true, lists
	}
}

// UpgradePackage puts another version of an installed package on, as Package
// Center does by itself.
func (f *Fake) UpgradePackage(id, version string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if p := f.packages().installed[id]; p != nil {
		p.version = version
	}
}

// SetPackageStatus changes an installed package's status.
func (f *Fake) SetPackageStatus(id, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if p := f.packages().installed[id]; p != nil {
		p.status = status
	}
}

// PackageStatus returns an installed package's status, and false when it is
// not installed.
func (f *Fake) PackageStatus(id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if p := f.packages().installed[id]; p != nil {
		return p.status, true
	}

	return "", false
}

// RefuseInstall makes the next install of id answer a negative progress with
// code, inside a success reply.
func (f *Fake) RefuseInstall(id string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().refuse[id] = code
}

// FailInstall makes the next install task of id finish unsuccessfully with
// code, leaving the package uninstalled.
func (f *Fake) FailInstall(id string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().fail[id] = code
}

// SetPackageDependency makes the installed package id depend on deps, as
// if it needed them; with none, it depends on nothing.
func (f *Fake) SetPackageDependency(id string, deps ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if p := f.packages().installed[id]; p != nil {
		p.deps = deps
	}
}

// AddPackageVolume offers another volume for packages.
func (f *Fake) AddPackageVolume(mountPoint string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.packages()
	s.volumes = append(s.volumes, mountPoint)
}

// SetPackageCenterBusy makes Package Center report another operation
// running, or not.
func (f *Fake) SetPackageCenterBusy(busy bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().busy = busy
}

// OccupyPackageCenter makes Package Center report another operation running for
// the next checks checks.
func (f *Fake) OccupyPackageCenter(checks int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().busyChecks = checks
}

// SetPackageUninstallable sets whether Package Center offers to uninstall an
// installed package.
func (f *Fake) SetPackageUninstallable(id string, can bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if p := f.packages().installed[id]; p != nil {
		p.ctlUninstall = can
	}
}

// FailInstallKeep makes the next install task of id report failure with
// code although the package is installed and runs.
func (f *Fake) FailInstallKeep(id string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.packages()
	s.fail[id], s.keep[id] = code, true
}

// BreakInstall makes the next install of id leave it installed but broken.
func (f *Fake) BreakInstall(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().broken[id] = true
}

// StartAfterInstall makes the next install of id start it, whatever
// installrunpackage asked.
func (f *Fake) StartAfterInstall(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().started[id] = true
}

// HoldInstall keeps the next install task of id unfinished, and the package
// installing, for polls status polls and package lists together.
func (f *Fake) HoldInstall(id string, polls int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().hold[id] = polls
}

// InstallVersion makes the next install of id put version on, instead of
// the catalogue's.
func (f *Fake) InstallVersion(id, version string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().version[id] = version
}

// PackageSetting returns a Package Center setting.
func (f *Fake) PackageSetting(key string) any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.packages().settings[key]
}

// SetPackageSetting changes a Package Center setting, as a change made in
// DSM would.
func (f *Fake) SetPackageSetting(key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.packages().settings[key] = v
}

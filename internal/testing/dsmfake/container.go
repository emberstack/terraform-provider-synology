package dsmfake

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Container Manager (SYNO.Docker.Project). A project lives in a folder of a
// shared folder, and its compose file is a File Station file there, so File
// Station checks see what create and update wrote and changes made through
// File Station reach get. Builds run instantly, one container per service,
// except that a project with a healthcheck shows BUILDING for a moment, as
// DSM does while compose waits for it; an image whose name ends in
// ".invalid" fails the pull. As on DSM, BUILD_FAILED stays through start and
// stop until a build succeeds, and a failed rebuild keeps the old containers.

// Codes DSM answers SYNO.Docker.Project with.
const (
	codeProjectFolderMissing  = 2100
	codeProjectBusy           = 2101
	codeProjectNameTaken      = 2102
	codeProjectFolderTaken    = 2103
	codeProjectNotFound       = 2104
	codeProjectComposeMissing = 2105
	codeProjectUpdateFailed   = 2200
	codeProjectBuildFailed    = 2201
	codeProjectStartFailed    = 2202
	codeProjectInvalidName    = 2206
	codeProjectNoLog          = 1202
)

// composeFileNames are the compose files DSM recognises, in its order of
// preference.
var composeFileNames = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

// slowBuild is how long a build with a healthcheck shows BUILDING.
const slowBuild = 1500 * time.Millisecond

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

type fakeProject struct {
	id, name, sharePath string
	status              string
	isPackage           bool
	// containers are the container names; containerID gives their ids.
	containers []string
	// running is whether the containers run.
	running bool
	log     *string
	// updated counts the changes that move updated_at.
	updated int
	// failNext holds, per method (start or stop), the output the next call
	// answers with instead of acting.
	failNext map[string]string
}

type containerState struct {
	projects map[string]*fakeProject
	next     int
	// before and after hold, per method, functions to run before the next
	// calls and right after their answers.
	before, after map[string][]func()
}

func init() {
	register(map[string]API{
		"SYNO.Docker.Project": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		if !strings.HasPrefix(key, "SYNO.Docker.Project.") {
			return false
		}

		f.mu.Lock()
		s := f.projects()

		var hook, after func()
		if queue := s.before[method]; len(queue) > 0 {
			hook, s.before[method] = queue[0], queue[1:]
		}

		if queue := s.after[method]; len(queue) > 0 {
			after, s.after[method] = queue[0], queue[1:]
		}
		f.mu.Unlock()

		if hook != nil {
			hook()
		}

		f.mu.Lock()
		finish := f.project(w, method, form)
		f.mu.Unlock()

		// A slow build answers once it is done; meanwhile other calls see it
		// BUILDING.
		if finish != nil {
			time.Sleep(slowBuild)

			f.mu.Lock()
			finish()
			f.mu.Unlock()
		}

		// The client reads the answer only once this returns, so the
		// change lands before its next call.
		if after != nil {
			after()
		}

		return true
	})
}

// BeforeContainerCall runs fn before the next SYNO.Docker.Project call of
// method, such as "list"; called again, it queues fn for the call after. fn
// may use the Fake's methods.
func (f *Fake) BeforeContainerCall(method string, fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.projects()
	if s.before == nil {
		s.before = map[string][]func(){}
	}

	s.before[method] = append(s.before[method], fn)
}

// AfterContainerCall runs fn right after the fake answers the next
// SYNO.Docker.Project call of method, as a change made in DSM between two of
// the provider's calls; called again, it queues fn for the call after. fn
// may use the Fake's methods.
func (f *Fake) AfterContainerCall(method string, fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.projects()
	if s.after == nil {
		s.after = map[string][]func(){}
	}

	s.after[method] = append(s.after[method], fn)
}

// FailNextContainerAction makes the next start or stop of project name
// answer success with output and "Exit Code: 1" as its log, and leaves the
// project as it was: DSM answers both with compose's output ending in
// compose's exit code, which a failed run makes non-zero.
func (f *Fake) FailNextContainerAction(name, method, output string) {
	if method != "start" && method != "stop" {
		f.t.Fatalf("dsmfake: FailNextContainerAction takes start or stop, not %s", method)
	}

	f.withProject(name, func(_ *containerState, p *fakeProject) {
		if p.failNext == nil {
			p.failNext = map[string]string{}
		}

		p.failNext[method] = output
	})
}

// projects returns the container state. Callers hold f.mu.
func (f *Fake) projects() *containerState {
	return familyState(f, "container", func() *containerState {
		return &containerState{projects: map[string]*fakeProject{}}
	})
}

// composeFile returns the path of the compose file DSM would use in folder,
// or "". Callers hold f.mu.
func (f *Fake) composeFile(folder string) string {
	for _, name := range composeFileNames {
		if n, ok := f.node(folder + "/" + name); ok && !n.dir {
			return folder + "/" + name
		}
	}

	return ""
}

// containerID is the Docker id of the container named name.
func containerID(name string) string {
	digest := sha256.Sum256([]byte(name))
	return hex.EncodeToString(digest[:])
}

// containerIDs are the ids of the project's containers, which it holds by
// name.
func (p *fakeProject) containerIDs() []string {
	ids := make([]string, 0, len(p.containers))
	for _, c := range p.containers {
		ids = append(ids, containerID(c))
	}

	return ids
}

// composeFiles counts the compose files in folder. Callers hold f.mu.
func (f *Fake) composeFiles(folder string) int {
	n := 0

	for _, name := range composeFileNames {
		if node, ok := f.node(folder + "/" + name); ok && !node.dir {
			n++
		}
	}

	return n
}

// projectReply is a project as list (full=false) or get, create and update
// answer it. Callers hold f.mu.
func (f *Fake) projectReply(p *fakeProject, full bool) map[string]any {
	state := ""
	if p.status == "BUILDING" || p.status == "BUILD_FAILED" {
		state = p.status
	}

	reply := map[string]any{
		"containerIds":            p.containerIDs(),
		"created_at":              "2026-01-01T00:00:00.000000Z",
		"enable_service_portal":   false,
		"id":                      p.id,
		"is_package":              p.isPackage,
		"name":                    p.name,
		"path":                    f.volumeOf(p.sharePath) + p.sharePath,
		"service_portal_name":     "",
		"service_portal_port":     0,
		"service_portal_protocol": "",
		"services":                nil,
		"share_path":              p.sharePath,
		"state":                   state,
		"status":                  p.status,
		"updated_at":              time.Date(2026, 1, 1, 0, 0, p.updated, 0, time.UTC).Format("2006-01-02T15:04:05.000000Z"),
		"version":                 2,
	}

	// With two compose files, DSM answers compose's warning about them,
	// split into words, before the ids in containerIds, inspects those words
	// as null containers, and shows a running project as WARNING.
	if f.composeFiles(p.sharePath) > 1 {
		warning := strings.Fields(fmt.Sprintf(`level=warning msg="Found multiple config files with supported names: %s"`, f.volumeOf(p.sharePath)+p.sharePath))
		reply["containerIds"] = append(warning, p.containerIDs()...)

		if p.status == "RUNNING" {
			reply["status"] = "WARNING"
		}
	}

	if full {
		containers := []any{}

		for _, c := range p.containers {
			status := "exited"
			if p.running {
				status = "running"
			}

			containers = append(containers, map[string]any{"Id": containerID(c), "Name": "/" + c, "State": map[string]any{"Running": p.running, "Status": status}})
		}

		reply["containers"] = containers
		if f.composeFiles(p.sharePath) > 1 {
			reply["containers"] = append([]any{nil, nil}, containers...)
		}

		if file := f.composeFile(p.sharePath); file != "" {
			n, _ := f.node(file)
			reply["content"] = string(n.data)
		}
	}

	return reply
}

// project serves SYNO.Docker.Project, and returns how to finish a slow build
// once the lock is released, or nil. Callers hold f.mu.
func (f *Fake) project(w http.ResponseWriter, method string, form url.Values) func() {
	s := f.projects()

	switch method {
	case "list":
		data := map[string]any{}
		for id, p := range s.projects {
			data[id] = f.projectReply(p, false)
		}

		replyOK(w, data)

		return nil
	case "get_share_info":
		folder, ok := jsonValue[string](form, "path")
		if !ok {
			replyFail(w, 101)
			return nil
		}

		if segments := strings.Split(strings.TrimPrefix(folder, "/"), "/"); !f.shareRoot("/" + segments[0]) {
			replyFail(w, codeProjectNoLog)
			return nil
		}

		info := map[string]any{"compose_path": "", "content": "", "is_docker_compose_yml_exist": false}
		if file := f.composeFile(folder); file != "" {
			n, _ := f.node(file)
			info = map[string]any{"compose_path": f.volumeOf(file) + file, "content": string(n.data), "is_docker_compose_yml_exist": true}
		}

		replyOK(w, info)

		return nil
	case "create":
		f.createProject(w, s, form)
		return nil
	}

	id, ok := jsonValue[string](form, "id")
	if !ok {
		replyFail(w, 101)
		return nil
	}

	p := s.projects[id]
	if p == nil {
		replyFail(w, codeProjectNotFound)
		return nil
	}

	if method == "get" {
		if f.composeFile(p.sharePath) == "" {
			replyFail(w, codeProjectComposeMissing)
			return nil
		}

		replyOK(w, f.projectReply(p, true))

		return nil
	}

	if method == "log" {
		if p.log == nil {
			replyFail(w, codeProjectNoLog)
			return nil
		}

		replyOK(w, *p.log)

		return nil
	}

	if p.status == "BUILDING" {
		replyFail(w, codeProjectBusy)
		return nil
	}

	setLog := func(text string) string {
		p.log = &text
		return text
	}

	if output, ok := p.failNext[method]; ok {
		delete(p.failNext, method)
		replyOK(w, map[string]any{"log": output + "Exit Code: 1\n"})

		return nil
	}

	switch method {
	case "update":
		content, ok := jsonValue[string](form, "content")
		file := f.composeFile(p.sharePath)

		switch {
		case !ok:
			replyFail(w, 101)
		case file == "":
			replyFail(w, codeProjectUpdateFailed)
		default:
			// DSM reads a project it never built as stopped once updated.
			if p.status == "CREATED" {
				p.status = "STOPPED"
			}

			p.updated++
			f.fs[file] = &fsNode{data: []byte(content)}
			replyOK(w, f.projectReply(p, true))
		}
	case "build":
		return f.buildProject(w, p, setLog)
	case "start":
		// DSM keeps the log and updated_at, and a status of BUILD_FAILED.
		if len(p.containers) == 0 {
			replyFail(w, codeProjectStartFailed)
			return nil
		}

		p.running = true
		if p.status != "BUILD_FAILED" {
			p.status = "RUNNING"
		}

		replyOK(w, map[string]any{"log": containerLines(p, "Starting", "Started") + "Exit Code: 0\n"})
	case "stop":
		// DSM keeps the log and a status of BUILD_FAILED.
		p.updated++

		if len(p.containers) > 0 {
			p.running = false
			if p.status != "BUILD_FAILED" {
				p.status = "STOPPED"
			}
		}

		replyOK(w, map[string]any{"log": containerLines(p, "Stopping", "Stopped") + "Exit Code: 0\n"})
	case "delete":
		delete(s.projects, id)
		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}

	return nil
}

func containerLines(p *fakeProject, verbs ...string) string {
	var b strings.Builder

	for _, c := range p.containers {
		for _, verb := range verbs {
			fmt.Fprintf(&b, " Container %s  %s\n", c, verb)
		}
	}

	return b.String()
}

// createProject serves create the way DSM checks it: the name, then the
// folder. Callers hold f.mu.
func (f *Fake) createProject(w http.ResponseWriter, s *containerState, form url.Values) {
	name, ok1 := jsonValue[string](form, "name")
	folder, ok2 := jsonValue[string](form, "share_path")
	content, ok3 := jsonValue[string](form, "content")
	portal, ok4 := jsonValue[bool](form, "enable_service_portal")

	if !ok1 || !ok2 || !ok3 || !ok4 {
		f.t.Errorf("dsmfake: SYNO.Docker.Project.create needs name, share_path, content and enable_service_portal as JSON")
		replyFail(w, 101)

		return
	}

	if portal {
		f.t.Errorf("dsmfake: SYNO.Docker.Project.create with the web portal on; the provider never asks for it")
	}

	if !projectName.MatchString(name) {
		replyFail(w, codeProjectInvalidName)
		return
	}

	for _, p := range s.projects {
		if p.name == name {
			replyFail(w, codeProjectNameTaken)
			return
		}
	}

	if n, ok := f.node(folder); !ok || !n.dir {
		replyFail(w, codeProjectFolderMissing)
		return
	}

	for _, p := range s.projects {
		if p.sharePath == folder {
			replyFail(w, codeProjectFolderTaken)
			return
		}
	}

	file := f.composeFile(folder)
	if file == "" {
		file = folder + "/compose.yaml"
	}

	f.fs[file] = &fsNode{data: []byte(content)}

	s.next++
	p := &fakeProject{id: fmt.Sprintf("00000000-0000-4000-8000-%012d", s.next), name: name, sharePath: folder, status: "CREATED"}
	s.projects[p.id] = p

	replyOK(w, f.projectReply(p, true))
}

// fakeService is the part of a compose service the fake reads.
type fakeService struct {
	Image       string `yaml:"image"`
	Healthcheck any    `yaml:"healthcheck"`
}

// buildProject runs a build: it fails without a compose file, on YAML that
// does not parse, and on an image whose name ends in ".invalid". A project
// with a healthcheck shows BUILDING until the returned function finishes the
// build. Callers hold f.mu.
func (f *Fake) buildProject(w http.ResponseWriter, p *fakeProject, setLog func(string) string) func() {
	// DSM moves updated_at when a build starts, also one that changes
	// nothing.
	p.updated++

	fail := func(text string) {
		setLog(text)
		p.status = "BUILD_FAILED"
		replyFail(w, codeProjectBuildFailed)
	}

	file := f.composeFile(p.sharePath)
	if file == "" {
		setLog("no configuration file provided: not found\n")
		replyFail(w, codeProjectBuildFailed)

		return nil
	}

	n, _ := f.node(file)

	var compose struct {
		Services map[string]fakeService `yaml:"services"`
	}

	if err := yaml.Unmarshal(n.data, &compose); err != nil {
		fail(fmt.Sprintf("parsing %s%s: %v\n", f.volumeOf(file), file, err))
		return nil
	}

	slow := false
	for _, svc := range compose.Services {
		slow = slow || svc.Healthcheck != nil
	}

	if !slow {
		f.runBuild(w, p, compose.Services, setLog, fail)
		return nil
	}

	prior := p.status
	p.status = "BUILDING"

	return func() {
		p.status = prior
		f.runBuild(w, p, compose.Services, setLog, fail)
	}
}

// runBuild pulls the images of services and starts one container for each.
// Callers hold f.mu.
func (f *Fake) runBuild(w http.ResponseWriter, p *fakeProject, compose map[string]fakeService, setLog func(string) string, fail func(string)) {
	services := make([]string, 0, len(compose))
	for name := range compose {
		services = append(services, name)
	}
	sort.Strings(services)

	var b strings.Builder

	for _, name := range services {
		image := compose[name].Image
		fmt.Fprintf(&b, " %s Pulling \n", name)

		if invalidImage(image) {
			fmt.Fprintf(&b, " %s Error \nError response from daemon: pull access denied for %s\n", name, image)
			fail(b.String())

			return
		}

		fmt.Fprintf(&b, " %s Pulled \n", name)
	}

	p.containers = p.containers[:0]
	for _, name := range services {
		p.containers = append(p.containers, p.name+"-"+name+"-1")
	}

	p.status = "RUNNING"
	p.running = true
	replyOK(w, map[string]any{"log": setLog(b.String() + containerLines(p, "Created", "Started") + "Exit Code: 0\n")})
}

// invalidImage reports an image whose name, without its tag, or whose
// registry host ends in ".invalid": its pull fails.
func invalidImage(image string) bool {
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image = image[:i]
	}

	host, _, _ := strings.Cut(image, "/")

	return strings.HasSuffix(image, ".invalid") || strings.HasSuffix(host, ".invalid")
}

// ContainerProject is a project as the fake holds it.
type ContainerProject struct {
	ID, Name, SharePath, Status string
	Containers                  int
	// Running is whether its containers run.
	Running bool
}

// AddContainerProject creates a project as Container Manager would, with
// its compose file, in status, and returns its id. isPackage marks one a
// package made.
func (f *Fake) AddContainerProject(name, folder, content, status string, isPackage bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !f.mkdirAll(folder) {
		f.t.Fatalf("dsmfake: cannot create %s: its shared folder is missing", folder)
	}

	file := f.composeFile(folder)
	if file == "" {
		file = folder + "/compose.yaml"
	}

	f.fs[file] = &fsNode{data: []byte(content)}

	s := f.projects()
	s.next++
	p := &fakeProject{id: fmt.Sprintf("00000000-0000-4000-8000-%012d", s.next), name: name, sharePath: folder, status: status, isPackage: isPackage}

	if status != "CREATED" && status != "BUILD_FAILED" {
		p.containers = []string{name + "-app-1"}
		p.running = status == "RUNNING" || status == "WARNING"
	}

	s.projects[p.id] = p

	return p.id
}

// FindContainerProject returns the project named name.
func (f *Fake) FindContainerProject(name string) (ContainerProject, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, p := range f.projects().projects {
		if p.name == name {
			return ContainerProject{ID: p.id, Name: p.name, SharePath: p.sharePath, Status: p.status, Containers: len(p.containers), Running: p.running}, true
		}
	}

	return ContainerProject{}, false
}

// SetContainerStatus changes a project's status as Container Manager would:
// STOPPED as if stopped there, BUILDING as if a build were running. RUNNING
// and WARNING start its containers, STOPPED stops them, and other statuses
// leave them as they are.
func (f *Fake) SetContainerStatus(name, status string) {
	f.withProject(name, func(_ *containerState, p *fakeProject) {
		p.status = status

		switch status {
		case "RUNNING", "WARNING":
			p.running = len(p.containers) > 0
		case "STOPPED":
			p.running = false
		}
	})
}

// RunContainers starts or stops a project's containers without changing its
// status, as a start or stop does to a project whose build failed.
func (f *Fake) RunContainers(name string, running bool) {
	f.withProject(name, func(_ *containerState, p *fakeProject) { p.running = running && len(p.containers) > 0 })
}

// ReplaceContainerProject gives a project a new id, as if deleted and created
// again outside Terraform.
func (f *Fake) ReplaceContainerProject(name string) {
	f.withProject(name, func(s *containerState, p *fakeProject) {
		delete(s.projects, p.id)
		s.next++
		p.id = fmt.Sprintf("00000000-0000-4000-8000-%012d", s.next)
		s.projects[p.id] = p
	})
}

// SetContainerProjectID gives a project the id id, such as the one it had
// before ReplaceContainerProject.
func (f *Fake) SetContainerProjectID(name, id string) {
	f.withProject(name, func(s *containerState, p *fakeProject) {
		delete(s.projects, p.id)
		p.id = id
		s.projects[p.id] = p
	})
}

// RemoveContainerProject deletes a project outside Terraform; its compose
// file stays.
func (f *Fake) RemoveContainerProject(name string) {
	f.withProject(name, func(s *containerState, p *fakeProject) { delete(s.projects, p.id) })
}

func (f *Fake) withProject(name string, change func(*containerState, *fakeProject)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.projects()

	ids := make([]string, 0, len(s.projects))
	for id := range s.projects {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	for _, id := range ids {
		if p := s.projects[id]; p.name == name {
			change(s, p)
			return
		}
	}

	f.t.Fatalf("dsmfake: no container project %s", name)
}

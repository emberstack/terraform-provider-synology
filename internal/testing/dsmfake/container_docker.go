package dsmfake

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Docker behind Container Manager: SYNO.Docker.Network, SYNO.Docker.Container,
// SYNO.Docker.Registry and SYNO.Docker.Image. Containers are the ones
// SYNO.Docker.Project builds (running while their project runs), plus any a
// test adds with AddDockerContainer; starting or stopping one here overrides
// its project's status until the project changes again. A pull runs at once
// on pull_start (or after SetPullPolls unfinished reports), and pull_status
// reports its end once; a repository whose name ends in ".invalid", or a tag
// starting with "tfacc-missing", fails to pull. SYNO.Entry.Request.Polling
// lists the pull tasks whose end nobody has read yet.

// Codes DSM answers these APIs with.
const (
	codeNetworkExists     = 1800
	codeNetworkMembership = 1801
	codeNetworkRefused    = 1802
	codeNetworkOverlap    = 1809
	codeContainerAbsent   = 117
	codeRegistryFailed    = 1051
	codeImageUnknown      = 1202
	codeImageDelete       = 1004
	codeTaskGone          = 117
)

type fakeNetwork struct {
	id, name, driver                     string
	subnet, iprange, gateway             string
	ipv6                                 bool
	ipv6Subnet, ipv6IPRange, ipv6Gateway string
	members                              []string
}

// fakeContainer is a container a test added, or the overlay of a project's
// container that was started or stopped here.
type fakeContainer struct {
	name, image string
	running     bool
	started     int
	isPackage   bool
	// project and updated tie an overlay to its project's state: when the
	// project changes, its status wins again.
	project string
	updated int
}

type fakeRegistry struct {
	name, url, username, password string
	trust, syno                   bool
}

type fakeImage struct {
	id, repository string
	tags           []string
}

type fakePull struct {
	repository, tag string
	failed          bool
	// polls is how many more pull_status replies report it unfinished.
	polls int
}

type dockerState struct {
	networks   map[string]*fakeNetwork
	containers map[string]*fakeContainer
	registries []*fakeRegistry
	using      string
	images     []*fakeImage
	// projectImages are the images projects' containers use, by
	// reference, with the project's name.
	projectImages map[string]string
	pulls         map[string]*fakePull
	// pullPolls is how many times a new pull reports itself unfinished;
	// endReadElsewhere has someone else read the reply reporting each
	// pull's end, as Container Manager's open UI does.
	pullPolls        int
	endReadElsewhere bool
	// emptyPullTasks is the pull-task list's data without any task, when
	// emptyPullTasksSet.
	emptyPullTasks    any
	emptyPullTasksSet bool
	// registryHold is how long a registry write waits before it is
	// applied; registryHeld counts the writes waiting, and registryOverlaps
	// the registry requests that arrived while one waited.
	registryHold     time.Duration
	registryHeld     int
	registryOverlaps int
	// before holds, by api.method, the hooks BeforeDockerCall queued.
	before map[string][]func()
	next   int
	clock  int
}

var dockerAPIs = []string{"SYNO.Docker.Network", "SYNO.Docker.Container", "SYNO.Docker.Registry", "SYNO.Docker.Image"}

const pollingAPI = "SYNO.Entry.Request.Polling"

func init() {
	apis := map[string]API{}
	for _, name := range dockerAPIs {
		apis[name] = API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"}
	}

	apis["SYNO.Docker.Registry"] = API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"}
	apis[pollingAPI] = API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"}

	register(apis, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if !slices.Contains(dockerAPIs, api) && api != pollingAPI {
			return false
		}

		f.mu.Lock()
		s := f.docker()

		var hook func()
		if queue := s.before[key]; len(queue) > 0 {
			hook, s.before[key] = queue[0], queue[1:]
		}
		f.mu.Unlock()

		if hook != nil {
			hook()
		}

		if api == "SYNO.Docker.Registry" {
			f.registryWindow(method)
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		switch api {
		case pollingAPI:
			f.pullTasks(w, method, form)
		case "SYNO.Docker.Network":
			f.dockerNetwork(w, method, form)
		case "SYNO.Docker.Container":
			f.container(w, method, form)
		case "SYNO.Docker.Registry":
			f.registry(w, method, form)
		default:
			f.image(w, method, form)
		}

		return true
	})
}

// docker returns the state of these APIs. Callers hold f.mu.
func (f *Fake) docker() *dockerState {
	return familyState(f, "docker", func() *dockerState {
		return &dockerState{
			networks: map[string]*fakeNetwork{
				"bridge": {id: hexID("bridge"), name: "bridge", driver: "bridge", subnet: "172.17.0.0/16", gateway: "172.17.0.1"},
				"host":   {id: hexID("host"), name: "host", driver: "host"},
			},
			containers: map[string]*fakeContainer{},
			registries: []*fakeRegistry{{name: "Docker Hub", url: "https://registry.hub.docker.com", trust: true, syno: true}},
			using:      "Docker Hub",
			pulls:      map[string]*fakePull{},

			projectImages: map[string]string{},
			// Containers of projects count as started at tick 1.
			clock: 1,
		}
	})
}

// hexID is a Docker-style id: 64 hex characters derived from seed.
func hexID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

// startedAt renders a clock tick as Docker's State.StartedAt.
func startedAt(tick int) string {
	if tick == 0 {
		return "0001-01-01T00:00:00Z"
	}

	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(tick) * time.Second).Format(time.RFC3339Nano)
}

// liveContainer is a container as list shows it.
type liveContainer struct {
	name, image, project string
	running, isPackage   bool
	started              int
}

// liveContainers returns every container, sorted by name. Callers hold f.mu.
func (f *Fake) liveContainers() []liveContainer {
	s := f.docker()

	var out []liveContainer

	for _, p := range f.projects().projects {
		images := f.composeImages(p.sharePath)

		for _, name := range p.containers {
			service := strings.TrimSuffix(strings.TrimPrefix(name, p.name+"-"), "-1")
			c := liveContainer{name: name, image: images[service], project: p.name, running: p.status == "RUNNING" || p.status == "WARNING", started: 1}
			if o := s.containers[name]; o != nil && o.project == p.name && o.updated == p.updated {
				c.running, c.started = o.running, o.started
			}

			out = append(out, c)
		}
	}

	for _, o := range s.containers {
		if o.project == "" {
			out = append(out, liveContainer{name: o.name, image: o.image, running: o.running, isPackage: o.isPackage, started: o.started})
		}
	}

	slices.SortFunc(out, func(a, b liveContainer) int { return strings.Compare(a.name, b.name) })

	return out
}

// composeImages returns the image of every service of the compose file in
// folder. Callers hold f.mu.
func (f *Fake) composeImages(folder string) map[string]string {
	images := map[string]string{}

	file := f.composeFile(folder)
	if file == "" {
		return images
	}

	n, _ := f.node(file)

	var compose struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}

	if yaml.Unmarshal(n.data, &compose) == nil {
		for name, svc := range compose.Services {
			images[name] = svc.Image
		}
	}

	return images
}

func (f *Fake) findLive(name string) (liveContainer, bool) {
	for _, c := range f.liveContainers() {
		if c.name == name {
			return c, true
		}
	}

	return liveContainer{}, false
}

// setRunning records a start or stop of container c. Callers hold f.mu.
func (f *Fake) setRunning(c liveContainer, running, restart bool) {
	s := f.docker()

	if running && (!c.running || restart) {
		s.clock++
		c.started = s.clock
	}

	o := &fakeContainer{name: c.name, image: c.image, running: running, started: c.started, isPackage: c.isPackage, project: c.project}

	if c.project != "" {
		for _, p := range f.projects().projects {
			if p.name == c.project {
				o.updated = p.updated
			}
		}
	}

	s.containers[c.name] = o
}

// container serves SYNO.Docker.Container. Callers hold f.mu.
func (f *Fake) container(w http.ResponseWriter, method string, form url.Values) {
	s := f.docker()

	if method == "list" {
		var items []map[string]any

		for _, c := range f.liveContainers() {
			networks := map[string]any{}

			for _, n := range s.networks {
				if slices.Contains(n.members, c.name) {
					networks[n.name] = map[string]any{"NetworkID": n.id, "IPAddress": "", "Gateway": n.gateway}
				}
			}

			labels := map[string]any{}
			if c.project != "" {
				labels["com.docker.compose.project"] = c.project
			}

			status, up := "exited", "stopped"
			if c.running {
				status, up = "running", "running"
			}

			items = append(items, map[string]any{
				"Image": c.image, "ImageID": imageID(c.image), "Labels": labels,
				"NetworkSettings": map[string]any{"Networks": networks},
				"State": map[string]any{
					"Dead": false, "Error": "", "ExitCode": 0, "FinishedAt": "0001-01-01T00:00:00Z", "OOMKilled": false, "Paused": false,
					"Pid": 0, "Restarting": false, "Running": c.running, "StartedAt": startedAt(c.started), "Status": status,
				},
				"cmd": "sleep infinity", "created": 1767225600, "enable_service_portal": false, "exporting": false, "finish_time": nil,
				"id": hexID("container/" + c.name), "image": c.image, "is_ddsm": false, "is_package": c.isPackage, "name": c.name,
				"services": nil, "status": up, "up_status": status, "up_time": nil,
			})
		}

		replyOK(w, map[string]any{"containers": orEmpty(items), "limit": len(items), "offset": 0, "total": len(items)})

		return
	}

	name, ok := jsonValue[string](form, "name")
	if !ok {
		replyFail(w, 114)
		return
	}

	// DSM answers 117, its "busy" code, for a container that does not
	// exist.
	c, found := f.findLive(name)
	if !found {
		replyFail(w, codeContainerAbsent)
		return
	}

	usage := map[string]any{"cpu": 0, "memory": 0, "memoryPercent": 0, "name": name}

	switch method {
	case "start":
		f.setRunning(c, true, false)
		usage["start_dependent_container"] = false
	case "stop":
		f.setRunning(c, false, false)
	case "restart":
		f.setRunning(c, true, true)
	case "signal":
		if sig, ok := jsonValue[int](form, "signal"); !ok || sig != 9 {
			f.neverSent("SYNO.Docker.Container.signal with a signal other than 9")
		}

		f.setRunning(c, false, false)
		usage = map[string]any{}
	default:
		replyFail(w, 103)
		return
	}

	replyOK(w, usage)
}

// imageID is the id of the image a reference names in the fake.
func imageID(ref string) string {
	return "sha256:" + hexID("image/"+ref)
}

// network serves SYNO.Docker.Network. Callers hold f.mu.
func (f *Fake) dockerNetwork(w http.ResponseWriter, method string, form url.Values) {
	s := f.docker()

	switch method {
	case "list":
		names := sortedKeys(s.networks)
		items := make([]map[string]any, 0, len(names))

		for _, name := range names {
			n := s.networks[name]
			item := map[string]any{
				"containers": append([]string{}, n.members...), "driver": n.driver, "enable_ipv6": n.ipv6, "gateway": n.gateway,
				"id": n.id, "iprange": n.iprange, "name": n.name, "subnet": n.subnet,
			}

			if n.ipv6 {
				item["ipv6_subnet"], item["ipv6_iprange"], item["ipv6_gateway"] = n.ipv6Subnet, n.ipv6IPRange, n.ipv6Gateway
			}

			items = append(items, item)
		}

		replyOK(w, map[string]any{"network": items})
	case "create":
		f.createNetwork(w, s, form)
	case "set":
		name, ok1 := jsonValue[string](form, "networkName")
		members, ok2 := jsonValue[[]string](form, "containers")

		n := s.networks[name]

		switch {
		case !ok1 || !ok2:
			replyFail(w, 114)
		case n == nil:
			// Container Manager's string for a missing network; no recording
			// pins the reply.
			replyFail(w, 1810)
		default:
			kept, added, removed, addFailed := []string{}, []string{}, []string{}, []map[string]any{}

			for _, m := range members {
				if _, found := f.findLive(m); !found {
					addFailed = append(addFailed, map[string]any{"container": m, "errMsg": "", "statusCode": 404})
					continue
				}

				kept = append(kept, m)

				if !slices.Contains(n.members, m) {
					added = append(added, m)
				}
			}

			for _, m := range n.members {
				if !slices.Contains(kept, m) {
					removed = append(removed, m)
				}
			}

			slices.Sort(kept)
			n.members = kept

			result := map[string]any{"add_failed": addFailed, "add_succeed": added, "remove_failed": []any{}, "remove_succeed": removed}

			// DSM applies what it can and fails the call, with the same
			// lists.
			if len(addFailed) > 0 {
				replyFailErrors(w, codeNetworkMembership, result)
				return
			}

			replyOK(w, result)
		}
	case "remove":
		var networks []map[string]any
		if v, ok := jsonValue[[]map[string]any](form, "networks"); ok {
			networks = v
		} else {
			replyFail(w, 114)
			return
		}

		failed := []map[string]any{}

		for _, item := range networks {
			name, _ := item["name"].(string)
			n := s.networks[name]

			switch {
			case n == nil:
				failed = append(failed, map[string]any{"errMsg": "", "network": name, "statusCode": 404})
			// 403 for a network with containers is recorded; for Docker's own
			// networks it is assumed.
			case len(n.members) > 0 || n.driver != "bridge" || name == "bridge":
				failed = append(failed, map[string]any{"errMsg": "", "network": name, "statusCode": 403})
			default:
				delete(s.networks, name)
			}
		}

		replyOK(w, map[string]any{"failed": failed})
	default:
		replyFail(w, 103)
	}
}

// createNetwork serves create the way DSM does: a subnet without a gateway
// is ignored, and Docker allocates one. Callers hold f.mu.
func (f *Fake) createNetwork(w http.ResponseWriter, s *dockerState, form url.Values) {
	name, ok := jsonValue[string](form, "name")
	if !ok {
		replyFail(w, 114)
		return
	}

	for _, key := range []string{"driver", "parent", "options"} {
		if _, sent := form[key]; sent {
			f.t.Errorf("dsmfake: SYNO.Docker.Network.create with %s; DSM's create has no such key", key)
		}
	}

	if s.networks[name] != nil {
		replyFail(w, codeNetworkExists)
		return
	}

	subnet, _ := jsonValue[string](form, "subnet")
	gateway, _ := jsonValue[string](form, "gateway")
	iprange, _ := jsonValue[string](form, "iprange")
	ipv6, _ := jsonValue[bool](form, "enable_ipv6")

	if subnet == "" || gateway == "" {
		s.next++
		subnet, gateway, iprange = fmt.Sprintf("192.168.%d.0/20", 128+16*(s.next%7)), fmt.Sprintf("192.168.%d.1", 128+16*(s.next%7)), ""
	}

	if mine, err := netip.ParsePrefix(subnet); err == nil {
		for _, other := range s.networks {
			if theirs, err := netip.ParsePrefix(other.subnet); err == nil && theirs.Overlaps(mine) {
				replyFail(w, codeNetworkOverlap)
				return
			}
		}
	}

	n := &fakeNetwork{id: hexID(fmt.Sprintf("network/%s/%d", name, s.next)), name: name, driver: "bridge", subnet: subnet, gateway: gateway, iprange: iprange, ipv6: ipv6}
	s.next++

	if ipv6 {
		n.ipv6Subnet, _ = jsonValue[string](form, "ipv6_subnet")
		n.ipv6IPRange, _ = jsonValue[string](form, "ipv6_iprange")
		n.ipv6Gateway, _ = jsonValue[string](form, "ipv6_gateway")

		if n.ipv6Subnet == "" {
			replyFail(w, codeNetworkRefused)
			return
		}
	}

	s.networks[name] = n
	replyOK(w, nil)
}

// registry serves SYNO.Docker.Registry. Callers hold f.mu.
func (f *Fake) registry(w http.ResponseWriter, method string, form url.Values) {
	s := f.docker()

	find := func(name string) int {
		return slices.IndexFunc(s.registries, func(r *fakeRegistry) bool { return r.name == name })
	}

	switch method {
	case "get":
		items := make([]map[string]any, 0, len(s.registries))

		for _, r := range s.registries {
			item := map[string]any{"enable_trust_SSC": r.trust, "name": r.name, "syno": r.syno, "url": r.url}
			if r.syno {
				item["enable_registry_mirror"], item["mirror_urls"] = false, []any{}
			} else {
				item["username"] = r.username
			}

			items = append(items, item)
		}

		replyOK(w, map[string]any{"offset": 0, "registries": items, "total": len(items), "using": s.using})
	case "create", "set":
		name, ok1 := jsonValue[string](form, "name")
		addr, ok2 := jsonValue[string](form, "url")
		username, ok3 := jsonValue[string](form, "username")
		password, ok4 := jsonValue[string](form, "password")
		trust, ok5 := jsonValue[bool](form, "enable_trust_SSC")
		mirror, _ := jsonValue[bool](form, "enable_registry_mirror")

		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
			f.t.Errorf("dsmfake: SYNO.Docker.Registry.%s needs name, url, username, password and enable_trust_SSC as JSON", method)
			replyFail(w, 114)

			return
		}

		if mirror {
			f.neverSent("SYNO.Docker.Registry.%s with mirrors on; the provider never sends them", method)
		}

		if method == "create" {
			if find(name) >= 0 {
				replyFail(w, codeRegistryFailed)
				return
			}

			s.registries = append(s.registries, &fakeRegistry{name: name, url: addr, username: username, password: password, trust: trust})
			replyOK(w, nil)

			return
		}

		oldname, _ := jsonValue[string](form, "oldname")
		if handle, _ := jsonValue[bool](form, "handle_mirror"); handle {
			f.neverSent("SYNO.Docker.Registry.set with handle_mirror; it restarts Docker")
		}

		// No recording pins a set of an entry DSM ships or does not have.
		i := find(oldname)
		if i < 0 || s.registries[i].syno {
			replyFail(w, codeRegistryFailed)
			return
		}

		r := s.registries[i]
		r.name, r.url, r.username, r.trust = name, addr, username, trust

		if password != "" {
			r.password = password
		}

		replyOK(w, nil)
	case "delete":
		name, _ := jsonValue[string](form, "name")

		// DSM answers success for a name it does not have. No recording pins
		// a delete of an entry DSM ships.
		i := find(name)
		switch {
		case i < 0:
		case s.registries[i].syno:
			replyFail(w, codeRegistryFailed)
			return
		default:
			s.registries = slices.Delete(s.registries, i, i+1)
		}

		replyOK(w, nil)
	default:
		replyFail(w, 103)
	}
}

// registryWindow holds a registry write for the time SetRegistryWriteHold
// set before it is applied, and counts a registry request, read or write,
// that arrives while a write is held: one that overlaps a write. Callers do
// not hold f.mu.
func (f *Fake) registryWindow(method string) {
	f.mu.Lock()
	s := f.docker()

	if s.registryHeld > 0 {
		s.registryOverlaps++
	}

	hold := s.registryHold
	if method == "get" || hold == 0 {
		f.mu.Unlock()
		return
	}

	s.registryHeld++
	f.mu.Unlock()

	time.Sleep(hold)

	f.mu.Lock()
	s.registryHeld--
	f.mu.Unlock()
}

// BeforeDockerCall runs fn before the next call of apiMethod, such as
// "SYNO.Docker.Network.list", on these APIs; called again, it queues fn for
// the call after. fn may use the Fake's methods.
func (f *Fake) BeforeDockerCall(apiMethod string, fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	if s.before == nil {
		s.before = map[string][]func(){}
	}

	s.before[apiMethod] = append(s.before[apiMethod], fn)
}

// SetRegistryWriteHold makes every SYNO.Docker.Registry create, set and
// delete wait d before it is applied, as a write of DSM's registry file
// takes time, and counts the registry requests that arrive meanwhile (see
// RegistryOverlaps).
func (f *Fake) SetRegistryWriteHold(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.docker().registryHold = d
}

// RegistryOverlaps returns how many registry requests arrived while a
// registry write was held.
func (f *Fake) RegistryOverlaps() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.docker().registryOverlaps
}

// image serves SYNO.Docker.Image. Callers hold f.mu.
func (f *Fake) image(w http.ResponseWriter, method string, form url.Values) {
	s := f.docker()
	f.removeProjectImages()

	switch method {
	case "list":
		items := make([]map[string]any, 0, len(s.images))

		for _, img := range s.images {
			items = append(items, map[string]any{
				"created": 1767225600, "description": "", "digest": "", "id": img.id, "remote_digest": "", "repository": img.repository,
				"size": 4400000, "tags": append([]string{}, img.tags...), "upgradable": false, "virtual_size": 4400000,
			})
		}

		replyOK(w, map[string]any{"images": items, "limit": len(items), "offset": 0, "total": len(items)})
	case "get":
		ref, _ := jsonValue[string](form, "identity")

		for _, img := range s.images {
			for _, tag := range img.tags {
				if ref == img.id || ref == img.repository+":"+tag {
					replyOK(w, map[string]any{"author": "", "cmd": []any{"sh"}, "digest": "sha256:" + hexID("digest/"+img.id), "docker_version": "",
						"entrypoint": []any{}, "env": []any{}, "id": img.id, "image": img.repository, "ports": []any{}, "size": 4400000, "tag": tag,
						"virtual_size": 4400000, "volumes": []any{}})

					return
				}
			}
		}

		replyFail(w, codeImageUnknown)
	case "pull_start":
		repo, ok1 := jsonValue[string](form, "repository")
		tag, ok2 := jsonValue[string](form, "tag")

		if !ok1 || !ok2 || repo == "" || tag == "" {
			replyFail(w, 114)
			return
		}

		s.next++
		id := fmt.Sprintf("@administrators/SYNO_DOCKER_IMAGE_PULL%016X", s.next)
		pull := &fakePull{repository: repo, tag: tag, failed: strings.HasSuffix(repo, ".invalid") || strings.HasPrefix(tag, "tfacc-missing"),
			polls: s.pullPolls}
		s.pulls[id] = pull

		// Without unfinished reports, the pull runs at once.
		if pull.polls == 0 {
			f.endPull(id)
		}

		replyOK(w, map[string]any{"task_id": id})
	case "pull_status":
		id, _ := jsonValue[string](form, "task_id")

		// A task is reported finished once and then forgotten: DSM answers
		// 117 for it. A failed pull answers 1202 once, then 117.
		p := s.pulls[id]
		if p == nil {
			replyFail(w, codeTaskGone)
			return
		}

		if p.polls > 0 {
			p.polls--
			if p.polls == 0 {
				f.endPull(id)
			}

			replyOK(w, map[string]any{"description": "", "downloaded": 0, "finished": false, "repository": "docker.io/" + p.repository, "tag": p.tag})

			return
		}

		delete(s.pulls, id)

		if p.failed {
			replyFail(w, codeImageUnknown)
			return
		}

		replyOK(w, map[string]any{"description": "", "downloaded": 1, "finished": true, "repository": p.repository, "tag": p.tag})
	case "delete":
		items, ok := jsonValue[[]struct {
			Repository string   `json:"repository"`
			Tags       []string `json:"tags"`
		}](form, "images")
		if !ok {
			replyFail(w, 114)
			return
		}

		for _, item := range items {
			for _, tag := range item.Tags {
				i := slices.IndexFunc(s.images, func(img *fakeImage) bool { return img.repository == item.Repository && slices.Contains(img.tags, tag) })
				if i < 0 {
					replyFail(w, codeImageDelete)
					return
				}

				img := s.images[i]

				// Docker only takes a tag off an image that has another one.
				if len(img.tags) == 1 && slices.ContainsFunc(f.liveContainers(), func(c liveContainer) bool { return c.image == item.Repository+":"+tag }) {
					replyFail(w, codeImageDelete)
					return
				}

				img.tags = slices.DeleteFunc(img.tags, func(t string) bool { return t == tag })

				if len(img.tags) == 0 {
					s.images = slices.Delete(s.images, i, i+1)
				}
			}
		}

		replyOK(w, map[string]any{})
	default:
		replyFail(w, 103)
	}
}

// removeProjectImages does what DSM's project delete does to images, which
// the project's handler cannot: an image a deleted project's containers
// used goes with the project, unless another container uses it. The fake
// notes the images projects use whenever an image call comes in, and
// removes those of projects that are gone. Callers hold f.mu.
func (f *Fake) removeProjectImages() {
	s := f.docker()

	live := map[string]bool{}
	for _, p := range f.projects().projects {
		live[p.name] = true
	}

	used := map[string]bool{}
	for _, c := range f.liveContainers() {
		used[c.image] = true

		if c.project != "" {
			s.projectImages[c.image] = c.project
		}
	}

	for ref, project := range s.projectImages {
		if live[project] || used[ref] {
			continue
		}

		delete(s.projectImages, ref)

		repo, tag := ref, "latest"
		if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
			repo, tag = ref[:i], ref[i+1:]
		}

		s.images = slices.DeleteFunc(s.images, func(img *fakeImage) bool { return img.repository == repo && slices.Contains(img.tags, tag) })
	}
}

// endPull ends the pull id: its image is listed, unless it failed, and its
// task waits for the status that reports the end, unless someone else read
// it. Callers hold f.mu.
func (f *Fake) endPull(id string) {
	s := f.docker()
	p := s.pulls[id]

	if !p.failed {
		f.addImage(p.repository, p.tag)
	}

	if s.endReadElsewhere {
		delete(s.pulls, id)
	}
}

// pullTasks serves SYNO.Entry.Request.Polling list: {admin: [task ids]} for
// the pull tasks DSM holds; without any, {admin: null}, which no recording
// pins, or what SetEmptyPullTaskReply set. Callers hold f.mu.
func (f *Fake) pullTasks(w http.ResponseWriter, method string, form url.Values) {
	prefix, ok := jsonValue[string](form, "task_id_prefix")
	if method != "list" || !ok {
		replyFail(w, 101)
		return
	}

	var ids []string

	for id := range f.docker().pulls {
		if _, name, _ := strings.Cut(id, "/"); strings.HasPrefix(name, prefix) {
			ids = append(ids, id)
		}
	}

	slices.Sort(ids)

	s := f.docker()

	switch {
	case len(ids) > 0:
		replyOK(w, map[string]any{"admin": ids})
	case s.emptyPullTasksSet:
		replyOK(w, s.emptyPullTasks)
	default:
		replyOK(w, map[string]any{"admin": nil})
	}
}

// PullTasks returns how many pull tasks DSM holds: started, and whose end
// nobody has read yet.
func (f *Fake) PullTasks() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.docker().pulls)
}

// SetEmptyPullTaskReply sets the data SYNO.Entry.Request.Polling list answers
// while DSM holds no pull task, in place of DSM's {admin: null}: nil for a
// reply without data, or any other value, such as an object without admin,
// which Container Manager's UI also reads as no task. No recording pins any of
// them.
func (f *Fake) SetEmptyPullTaskReply(data any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	s.emptyPullTasks, s.emptyPullTasksSet = data, true
}

// SetPullPolls makes every pull started from now on report itself
// unfinished n times before it ends; its image is listed once it has.
func (f *Fake) SetPullPolls(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.docker().pullPolls = n
}

// ReadPullEndsElsewhere has someone else, such as Container Manager's open
// UI, read the reply that reports each pull's end, as soon as it ends: DSM
// then forgets the task, and pull_status answers 117 for it.
func (f *Fake) ReadPullEndsElsewhere() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.docker().endReadElsewhere = true
}

// addImage adds repository:tag, unless an image has it already. Callers hold
// f.mu.
func (f *Fake) addImage(repository, tag string) {
	s := f.docker()

	for _, img := range s.images {
		if img.repository == repository && slices.Contains(img.tags, tag) {
			return
		}
	}

	s.images = append(s.images, &fakeImage{id: imageID(repository + ":" + tag), repository: repository, tags: []string{tag}})
}

// DockerContainer is a container as the fake lists it.
type DockerContainer struct {
	Name, Image string
	Running     bool
	// Started counts the fake's starts: it changes on every start and
	// restart.
	Started int
}

// DockerContainer returns the container named name.
func (f *Fake) DockerContainer(name string) (DockerContainer, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, ok := f.findLive(name)

	return DockerContainer{Name: c.name, Image: c.image, Running: c.running, Started: c.started}, ok
}

// AddDockerContainer adds a container outside any project, made from image;
// isPackage marks one a DSM package runs.
func (f *Fake) AddDockerContainer(name, image string, running, isPackage bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	s.clock++
	s.containers[name] = &fakeContainer{name: name, image: image, running: running, started: s.clock, isPackage: isPackage}
}

// RemoveDockerContainer deletes a container AddDockerContainer added.
func (f *Fake) RemoveDockerContainer(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.docker().containers, name)
}

// SetDockerContainerRunning starts or stops a container as if in Container
// Manager.
func (f *Fake) SetDockerContainerRunning(name string, running bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	c, ok := f.findLive(name)
	if !ok {
		f.t.Fatalf("dsmfake: no container %s", name)
	}

	f.setRunning(c, running, false)
}

// DockerNetwork is a network as the fake holds it.
type DockerNetwork struct {
	ID, Name, Subnet, Gateway, IPRange string
	Members                            []string
}

// DockerNetwork returns the network named name.
func (f *Fake) DockerNetwork(name string) (DockerNetwork, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := f.docker().networks[name]
	if n == nil {
		return DockerNetwork{}, false
	}

	return DockerNetwork{ID: n.id, Name: n.name, Subnet: n.subnet, Gateway: n.gateway, IPRange: n.iprange, Members: append([]string(nil), n.members...)}, true
}

// AddDockerNetwork creates a bridge network as if in Container Manager or by
// compose, with members connected.
func (f *Fake) AddDockerNetwork(name, subnet, gateway string, members ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	s.next++
	s.networks[name] = &fakeNetwork{id: hexID(fmt.Sprintf("network/%s/%d", name, s.next)), name: name, driver: "bridge", subnet: subnet, gateway: gateway, members: members}
}

// ReplaceDockerNetwork gives a network a new id, as if removed and created
// again outside Terraform.
func (f *Fake) ReplaceDockerNetwork(name string) {
	f.withNetwork(name, func(s *dockerState, n *fakeNetwork) {
		s.next++
		n.id = hexID(fmt.Sprintf("network/%s/%d", name, s.next))
	})
}

// RemoveDockerNetwork removes a network outside Terraform.
func (f *Fake) RemoveDockerNetwork(name string) {
	f.withNetwork(name, func(s *dockerState, _ *fakeNetwork) { delete(s.networks, name) })
}

// ConnectDockerNetwork connects container to a network outside Terraform.
func (f *Fake) ConnectDockerNetwork(name, container string) {
	f.withNetwork(name, func(_ *dockerState, n *fakeNetwork) {
		n.members = append(n.members, container)
		slices.Sort(n.members)
	})
}

// DisconnectDockerNetwork disconnects container from a network outside
// Terraform, as a compose project's delete does.
func (f *Fake) DisconnectDockerNetwork(name, container string) {
	f.withNetwork(name, func(_ *dockerState, n *fakeNetwork) {
		n.members = slices.DeleteFunc(n.members, func(m string) bool { return m == container })
	})
}

func (f *Fake) withNetwork(name string, change func(*dockerState, *fakeNetwork)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	if n := s.networks[name]; n != nil {
		change(s, n)
		return
	}

	f.t.Fatalf("dsmfake: no network %s", name)
}

// DockerRegistry is a registry entry as the fake holds it.
type DockerRegistry struct {
	Name, URL, Username string
	TrustSelfSigned     bool
}

// DockerRegistry returns the registry entry named name.
func (f *Fake) DockerRegistry(name string) (DockerRegistry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, r := range f.docker().registries {
		if r.name == name {
			return DockerRegistry{Name: r.name, URL: r.url, Username: r.username, TrustSelfSigned: r.trust}, true
		}
	}

	return DockerRegistry{}, false
}

// RegistryPassword reports whether the entry named name holds password. It
// never returns the password.
func (f *Fake) RegistryPassword(name, password string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, r := range f.docker().registries {
		if r.name == name {
			return r.password == password
		}
	}

	return false
}

// AddDockerRegistry adds a registry entry as if in Container Manager.
func (f *Fake) AddDockerRegistry(name, url, username string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	s.registries = append(s.registries, &fakeRegistry{name: name, url: url, username: username})
}

// SetDockerRegistry changes an entry's URL as if in Container Manager.
func (f *Fake) SetDockerRegistry(name, url string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, r := range f.docker().registries {
		if r.name == name {
			r.url = url
			return
		}
	}

	f.t.Fatalf("dsmfake: no registry %s", name)
}

// RemoveDockerRegistry deletes an entry outside Terraform.
func (f *Fake) RemoveDockerRegistry(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	s.registries = slices.DeleteFunc(s.registries, func(r *fakeRegistry) bool { return r.name == name })
}

// DockerImage is an image as the fake holds it.
type DockerImage struct {
	ID, Repository string
	Tags           []string
}

// DockerImage returns the image that carries repository:tag.
func (f *Fake) DockerImage(repository, tag string) (DockerImage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, img := range f.docker().images {
		if img.repository == repository && slices.Contains(img.tags, tag) {
			return DockerImage{ID: img.id, Repository: img.repository, Tags: append([]string(nil), img.tags...)}, true
		}
	}

	return DockerImage{}, false
}

// AddDockerImage adds repository:tag as if pulled in Container Manager.
func (f *Fake) AddDockerImage(repository, tag string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.addImage(repository, tag)
}

// TagDockerImage gives the image repository:tag has a second tag.
func (f *Fake) TagDockerImage(repository, tag, second string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, img := range f.docker().images {
		if img.repository == repository && slices.Contains(img.tags, tag) {
			img.tags = append(img.tags, second)
			return
		}
	}

	f.t.Fatalf("dsmfake: no image %s:%s", repository, tag)
}

// MoveDockerImageTag moves repository:tag to a new image, as a pull of a
// newer image under the same tag does.
func (f *Fake) MoveDockerImageTag(repository, tag string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	for _, img := range s.images {
		if img.repository == repository && slices.Contains(img.tags, tag) {
			s.next++
			img.id = imageID(fmt.Sprintf("%s:%s/%d", repository, tag, s.next))

			return
		}
	}

	f.t.Fatalf("dsmfake: no image %s:%s", repository, tag)
}

// RemoveDockerImage deletes an image outside Terraform.
func (f *Fake) RemoveDockerImage(repository, tag string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.docker()
	s.images = slices.DeleteFunc(s.images, func(img *fakeImage) bool { return img.repository == repository && slices.Contains(img.tags, tag) })
}

package container

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The statuses DSM reports for a project. WARNING means some of its
// containers are down; ERROR all of them. BUILD_FAILED stays through start
// and stop until a build succeeds, and a failed rebuild keeps the containers
// of the last good build, running.
const (
	StatusCreated     = "CREATED"
	StatusBuilding    = "BUILDING"
	StatusBuildFailed = "BUILD_FAILED"
	StatusRunning     = "RUNNING"
	StatusStopped     = "STOPPED"
	StatusWarning     = "WARNING"
	StatusError       = "ERROR"
)

// ComposeFileNames are the compose file names DSM recognises in a project
// folder, in its order of preference.
var ComposeFileNames = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

// statuses are the statuses DSM is known to report.
var statuses = []string{StatusCreated, StatusBuilding, StatusBuildFailed, StatusRunning, StatusStopped, StatusWarning, StatusError}

// namePattern is what compose accepts as a project name.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidName reports whether name is a compose project name: lowercase
// letters, digits, "-" and "_", starting with a letter or digit.
func ValidName(name string) bool {
	return namePattern.MatchString(name)
}

// Project is one Container Manager project. ID and Name are always set; other
// fields DSM did not return are nil.
type Project struct {
	ID   string
	Name string
	// SharePath is the project folder as a NAS path, such as /docker/app.
	SharePath *string
	// RealPath is the folder on its volume, such as /volume1/docker/app.
	RealPath  *string
	Status    *string
	IsPackage *bool
	CreatedAt *string
	// UpdatedAt is when DSM last changed the project: an update, a stop, or
	// the start of a build, also one that changes nothing. Reads leave it.
	UpdatedAt *string
	// Content is the compose file's content; only get returns it.
	Content *string
	// ContainerIDs are the project's containers; none until it is built.
	ContainerIDs []string
	// Running is how many of its containers run; only get returns it.
	Running *int
}

// StatusName returns the project's status when it is one DSM is known to
// report, and "an unknown status" otherwise: diagnostics carry no other DSM
// text.
func (p Project) StatusName() string {
	if p.Status == nil || !slices.Contains(statuses, *p.Status) {
		return "an unknown status"
	}

	return *p.Status
}

// StatusIs reports whether the project's status is one of statuses.
func (p Project) StatusIs(statuses ...string) bool {
	return p.Status != nil && slices.Contains(statuses, *p.Status)
}

// Package reports whether a DSM package made the project.
func (p Project) Package() bool {
	return p.IsPackage != nil && *p.IsPackage
}

// decode reads one project of a reply of m. The id and name bind state, so
// they must be there. Every project read registers its id with the write
// guard under its name.
func decode(c *client.Client, m client.Method, o dsm.Object) (Project, error) {
	id, name := o.String("id"), o.String("name")
	if id == nil || *id == "" || name == nil || *name == "" {
		return Project{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "a project lacks its id or name"}
	}

	sharePath := o.String("share_path")

	// The guard admits writes to a project whose name and shared folder both
	// carry the write prefix: two strings start with the prefix exactly when
	// their common prefix does.
	c.SeeID(api, *id, commonPrefix(*name, shareOf(sharePath)))

	var listed []string
	if raw, ok := o["containerIds"]; ok {
		if err := json.Unmarshal(raw, &listed); err != nil {
			return Project{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "a project's containerIds is not a list of ids"}
		}
	}

	// In a folder with two compose files, get answers compose's warning
	// about them, split into words, as containerIds: only ids count.
	var containers []string
	for _, id := range listed {
		if containerID.MatchString(id) {
			containers = append(containers, id)
		}
	}

	running, err := countRunning(o)
	if err != nil {
		return Project{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "a project's containers lack their state"}
	}

	return Project{
		ContainerIDs: containers,
		Running:      running,
		ID:           *id,
		Name:         *name,
		SharePath:    sharePath,
		RealPath:     o.String("path"),
		Status:       o.String("status"),
		IsPackage:    o.Bool("is_package"),
		CreatedAt:    o.String("created_at"),
		UpdatedAt:    o.String("updated_at"),
		Content:      o.String("content"),
	}, nil
}

// containerID is a Docker container id.
var containerID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// countRunning counts the containers get's docker inspect output shows
// running; nil when the reply has none (list). Entries that are null, as for
// the words of a compose warning in containerIds, are no containers.
func countRunning(o dsm.Object) (*int, error) {
	raw, ok := o["containers"]
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return nil, nil
	}

	var containers []*struct {
		State *struct {
			Running *bool `json:"Running"`
		} `json:"State"`
	}

	if err := json.Unmarshal(raw, &containers); err != nil {
		return nil, err
	}

	n := 0

	for _, c := range containers {
		switch {
		case c == nil:
		case c.State == nil || c.State.Running == nil:
			return nil, fmt.Errorf("a container without State.Running")
		case *c.State.Running:
			n++
		}
	}

	return &n, nil
}

// shareOf returns the shared folder name of a NAS path, or "".
func shareOf(nasPath *string) string {
	if nasPath == nil {
		return ""
	}

	share, _, _ := strings.Cut(strings.TrimPrefix(*nasPath, "/"), "/")

	return share
}

func commonPrefix(a, b string) string {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}

	return a[:n]
}

// List returns every project, sorted by name, without content.
func List(ctx context.Context, c *client.Client) ([]Project, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodList, client.Params{}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeKeyed(MethodList, data, "id")
	if err != nil {
		return nil, err
	}

	projects := make([]Project, 0, len(items))
	for _, o := range items {
		p, err := decode(c, MethodList, o)
		if err != nil {
			return nil, err
		}

		projects = append(projects, p)
	}

	slices.SortFunc(projects, func(a, b Project) int { return strings.Compare(a.Name, b.Name) })

	return projects, nil
}

// Find returns the project named exactly name, or found=false when the list
// does not contain it.
func Find(ctx context.Context, c *client.Client, name string) (Project, bool, error) {
	projects, err := List(ctx, c)
	if err != nil {
		return Project{}, false, err
	}

	for _, p := range projects {
		if p.Name == name {
			return p, true, nil
		}
	}

	return Project{}, false, nil
}

// Names returns every project name.
func Names(ctx context.Context, c *client.Client) ([]string, error) {
	projects, err := List(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(projects))
	for _, p := range projects {
		names = append(names, p.Name)
	}

	return names, nil
}

// Get returns the project id with its compose content. DSM answers
// CodeNotFound for an unknown id and CodeComposeMissing when the compose file
// is gone.
func Get(ctx context.Context, c *client.Client, id string) (Project, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodGet, client.Params{"id": id}, &data); err != nil {
		return Project{}, err
	}

	p, err := decode(c, MethodGet, data)
	if err != nil {
		return Project{}, err
	}

	if p.ID != id || p.Content == nil {
		return Project{}, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply is not the project asked for, with its content"}
	}

	return p, nil
}

// Folder is what DSM reports about a project folder's compose file.
type Folder struct {
	// ComposePath is the compose file DSM would use, on its volume, such as
	// /volume1/docker/app/compose.yaml; empty when there is none.
	ComposePath string
	Content     string
	HasCompose  bool
}

// ComposeName returns the file name of the compose file DSM would use.
func (f Folder) ComposeName() string {
	if f.ComposePath == "" {
		return ""
	}

	return path.Base(f.ComposePath)
}

// ShareInfo reads the compose file of the folder at sharePath, such as
// /docker/app. A folder that does not exist reads as one without a compose
// file; a shared folder that does not exist answers CodeNoLog.
func ShareInfo(ctx context.Context, c *client.Client, sharePath string) (Folder, error) {
	var data struct {
		ComposePath *string `json:"compose_path"`
		Content     *string `json:"content"`
		Exists      *bool   `json:"is_docker_compose_yml_exist"`
	}

	if err := c.Call(ctx, MethodShareInfo, client.Params{"path": sharePath}, &data); err != nil {
		return Folder{}, err
	}

	if data.ComposePath == nil || data.Content == nil || data.Exists == nil || *data.Exists != (*data.ComposePath != "") {
		return Folder{}, &client.UnexpectedReplyError{API: MethodShareInfo.API, Method: MethodShareInfo.Name, What: "the reply lacks compose_path, content or is_docker_compose_yml_exist"}
	}

	if *data.ComposePath != "" && !slices.Contains(ComposeFileNames, path.Base(*data.ComposePath)) {
		return Folder{}, &client.UnexpectedReplyError{API: MethodShareInfo.API, Method: MethodShareInfo.Name, What: "compose_path names a file that is not a compose file"}
	}

	return Folder{ComposePath: *data.ComposePath, Content: *data.Content, HasCompose: *data.Exists}, nil
}

// Log returns the output DSM kept from the project's last action. A start or
// stop of a project whose build failed leaves the build's output, and a start
// answering CodeStartFailed writes none, so only a build's own failure is
// sure to be what log shows.
func Log(ctx context.Context, c *client.Client, id string) (string, error) {
	var data string

	if err := c.Call(ctx, MethodLog, client.Params{"id": id}, &data); err != nil {
		return "", err
	}

	return data, nil
}

// terminalEscape is an ANSI escape sequence, such as a colour.
var terminalEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

// Tail returns at most the last lines non-empty lines of log, each cut to
// width characters, without terminal escapes or control characters other
// than tabs.
func Tail(log string, lines, width int) []string {
	var out []string

	log = terminalEscape.ReplaceAllString(log, "")

	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(strings.Map(func(r rune) rune {
			if r != '\t' && (r < 0x20 || (r >= 0x7f && r < 0xa0)) {
				return -1
			}

			return r
		}, line), " ")
		if strings.TrimSpace(line) == "" {
			continue
		}

		if utf8.RuneCountInString(line) > width {
			line = string([]rune(line)[:width]) + "…"
		}

		out = append(out, line)
	}

	if len(out) > lines {
		out = out[len(out)-lines:]
	}

	return out
}

var exitCode = regexp.MustCompile(`(?m)^Exit Code: (-?\d+)\s*$`)

// ExitCode returns the exit code an action's log ends with, or false when it
// reports none.
func ExitCode(log string) (int, bool) {
	matches := exitCode.FindAllStringSubmatch(log, -1)
	if len(matches) == 0 {
		return 0, false
	}

	n, err := strconv.Atoi(matches[len(matches)-1][1])

	return n, err == nil
}

// ActionError is a build, start or stop that failed, with the end of the
// output compose wrote. The output is the user's own compose run (image
// pulls, container starts and their errors), so it is shown as it is: the one
// diagnostic that carries DSM text. Withheld marks an action whose output is
// not shown at all, for a compose file the provider never sees, which may hold
// secrets compose quotes in its errors.
type ActionError struct {
	Project  string
	Action   string
	Err      error
	Tail     []string
	Withheld bool
}

func (e *ActionError) Error() string {
	msg := fmt.Sprintf("%s of Container Manager project %q failed", e.Action, e.Project)
	if e.Err != nil && client.IsSafe(e.Err) {
		msg += ": " + e.Err.Error()
	}

	switch {
	case e.Withheld:
		return msg + ". Compose's output is not shown, because it can quote the compose file, which may hold secrets; read it in " +
			"Container Manager > Project > " + e.Project + " > Action log."
	case len(e.Tail) == 0:
		return msg + ". DSM kept no output for it; see Container Manager > Project > Action log."
	}

	return msg + ". The end of compose's output:\n\n" + strings.Join(e.Tail, "\n")
}

func (e *ActionError) Unwrap() error { return e.Err }

// SafeError marks the message as fit to show: the output is the user's own.
func (e *ActionError) SafeError() {}

// decodeLog reads an action's {log} reply.
func decodeLog(m client.Method, raw json.RawMessage) (string, error) {
	var data struct {
		Log *string `json:"log"`
	}

	if err := json.Unmarshal(raw, &data); err != nil || data.Log == nil {
		return "", &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply has no log"}
	}

	return *data.Log, nil
}

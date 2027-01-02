package pkgcenter

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The statuses DSM reports for an installed package that is not being worked
// on and is not broken. A package that cannot be started or stopped, such as
// File Station, reports running.
const (
	StatusRunning = "running"
	StatusStopped = "stop"
)

// transient are the statuses of a package DSM is working on.
var transient = []string{"installing", "upgrading", "repairing", "uninstalling", "starting", "stopping", "downloading", "queueing", "loading"}

// broken are the statuses of a package that cannot run as it is.
var broken = []string{
	"broken", "volume_unmounted", "version_limit", "non_support", "license_error", "broken_by_other", "stopped_by_dep_limit", "start_failed",
}

// InstallTypeSystem marks packages DSM itself depends on. DSM installs one
// with DSM itself, on no volume, whatever volume the install names. Package
// Center's script takes InstallTypeSystemHidden for one as well; no DSM was
// seen reporting it.
const (
	InstallTypeSystem       = "system"
	InstallTypeSystemHidden = "system_hidden"
)

// systemInstallType reports an install type of a package DSM installs with DSM
// itself.
func systemInstallType(t *string) bool {
	return t != nil && (*t == InstallTypeSystem || *t == InstallTypeSystemHidden)
}

// listAdditional are the fields Package list is asked for.
var listAdditional = []string{"status", "startable", "install_type", "installed_info", "ctl_uninstall", "is_uninstall_pages", "beta", "autoupdate", "dsm_apps"}

// Package is one installed package. ID, DisplayName and Version are always
// set. A pointer is nil when DSM did not return the field; Broken is then
// false and DSMApps empty.
type Package struct {
	// ID is the package's id in Package Center, such as PDFViewer.
	ID string
	// DisplayName is its name as Package Center shows it, such as PDF Viewer.
	DisplayName string
	Version     string
	Status      *string
	// Startable reports whether the package can be started and stopped.
	Startable *bool
	// InstallType is "system" for packages DSM itself depends on.
	InstallType *string
	// CanUninstall is DSM's ctl_uninstall.
	CanUninstall *bool
	// UninstallPages reports an uninstall wizard, whose answers the provider
	// does not send.
	UninstallPages      *bool
	Beta                *bool
	AutoUpdate          *bool
	AutoUpdateImportant *bool
	// Path is where the package is installed, such as
	// /volume1/@appstore/PDFViewer.
	Path *string
	// Broken reports installed_info's is_broken or is_brick.
	Broken bool
	// DSMApps is the space-separated list of the package's desktop
	// applications, as DSM lists it.
	DSMApps string
}

// StatusIs reports whether the package's status is one of statuses.
func (p Package) StatusIs(statuses ...string) bool {
	return p.Status != nil && slices.Contains(statuses, *p.Status)
}

// Busy reports a status DSM is still working on.
func (p Package) Busy() bool {
	return p.StatusIs(transient...)
}

// Faulty reports a package that cannot run as it is.
func (p Package) Faulty() bool {
	return p.Broken || p.StatusIs(broken...)
}

// Running reports a package that runs.
func (p Package) Running() bool {
	return p.StatusIs(StatusRunning)
}

// System reports a package DSM itself depends on.
func (p Package) System() bool {
	return systemInstallType(p.InstallType)
}

// Volume returns the volume the package is installed on, such as /volume1,
// or "" for a package installed with DSM itself.
func (p Package) Volume() string {
	if p.Path == nil || !strings.HasPrefix(*p.Path, "/volume") {
		return ""
	}

	first, _, _ := strings.Cut(strings.TrimPrefix(*p.Path, "/"), "/")

	return "/" + first
}

// Apps returns the package's desktop applications, never nil.
func (p Package) Apps() []string {
	return strings.Fields(p.DSMApps)
}

func decodePackage(m client.Method, o dsm.Object) (Package, error) {
	id, name, version := o.String("id"), o.String("name"), o.String("version")
	if id == nil || *id == "" || name == nil || version == nil {
		return Package{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "a package lacks its id, name or version"}
	}

	var add dsm.Object
	if raw, ok := o["additional"]; ok {
		_ = json.Unmarshal(raw, &add)
	}

	p := Package{
		ID:                  *id,
		DisplayName:         *name,
		Version:             *version,
		Status:              add.String("status"),
		Startable:           add.Bool("startable"),
		InstallType:         add.String("install_type"),
		CanUninstall:        add.Bool("ctl_uninstall"),
		UninstallPages:      add.Bool("is_uninstall_pages"),
		Beta:                add.Bool("beta"),
		AutoUpdate:          add.Bool("autoupdate"),
		AutoUpdateImportant: add.Bool("autoupdate_important"),
	}

	if apps := add.String("dsm_apps"); apps != nil {
		p.DSMApps = *apps
	}

	var info dsm.Object
	if raw, ok := add["installed_info"]; ok && json.Unmarshal(raw, &info) == nil {
		p.Path = info.String("path")
		p.Broken = dsm.IsTrue(info.Bool("is_broken")) || dsm.IsTrue(info.Bool("is_brick"))
	}

	return p, nil
}

// List returns every installed package, sorted by id.
func List(ctx context.Context, c *client.Client) ([]Package, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodList, client.Params{"additional": listAdditional}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodList, data, "packages")
	if err != nil {
		return nil, err
	}

	out := make([]Package, 0, len(items))

	for _, o := range items {
		p, err := decodePackage(MethodList, o)
		if err != nil {
			return nil, err
		}

		out = append(out, p)
	}

	slices.SortFunc(out, func(a, b Package) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}

// Find returns the installed package id, or found=false.
func Find(ctx context.Context, c *client.Client, id string) (Package, bool, error) {
	packages, err := List(ctx, c)
	if err != nil {
		return Package{}, false, err
	}

	for _, p := range packages {
		if p.ID == id {
			return p, true, nil
		}
	}

	return Package{}, false, nil
}

// CatalogEntry is one package of Synology's catalogue.
type CatalogEntry struct {
	ID          string
	DisplayName string
	Version     string
	Beta        bool
	Size        *int64
	// QuickInstall is false for a package DSM installs only through its
	// installation wizard.
	QuickInstall bool
	// Paid reports a package whose type is not 0. That this marks a package
	// that must be bought is an assumption. In the catalogue read on DSM 7.4.1
	// only AntiVirus-McAfee has another type, 2; price is null on every package,
	// that one included, and no other key is named after a price or a purchase.
	// What DSM answers to an install of it was never seen.
	Paid bool
	// Source is "syno" for Synology's own catalogue.
	Source      *string
	InstallType *string
	// DependsOn and ConflictsWith are package ids, sorted, never nil.
	DependsOn     []string
	ConflictsWith []string

	raw dsm.Object
}

// FromSynology reports a package of Synology's own catalogue. Catalog asks for
// no other source, so an entry without one is Synology's too.
func (e CatalogEntry) FromSynology() bool {
	return e.Source == nil || *e.Source == "syno"
}

// System reports a package DSM installs with DSM itself, as Package Center
// decides it from the catalogue: it asks no volume for one.
func (e CatalogEntry) System() bool {
	return systemInstallType(e.InstallType)
}

// keysOf returns the sorted keys of the object in o's field key; none when the
// field is missing or no object.
func keysOf(o dsm.Object, key string) []string {
	keys := []string{}

	var m map[string]json.RawMessage
	if raw, ok := o[key]; ok && json.Unmarshal(raw, &m) == nil {
		keys = slices.AppendSeq(keys, maps.Keys(m))
	}

	slices.Sort(keys)

	return keys
}

// Catalog returns Synology's catalogue of packages for this DSM, or of beta
// packages, sorted by id. DSM fetches it from Synology, so it needs DSM to
// reach the Internet.
func Catalog(ctx context.Context, c *client.Client, beta bool) ([]CatalogEntry, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodCatalog, client.Params{"blforcereload": false, "blloadothers": false}, &data); err != nil {
		return nil, err
	}

	key := "packages"
	if beta {
		key = "beta_packages"
	}

	items, err := dsm.DecodeArray(MethodCatalog, data[key])
	if err != nil {
		return nil, err
	}

	out := make([]CatalogEntry, 0, len(items))

	for _, o := range items {
		id, version := o.String("id"), o.String("version")
		if id == nil || *id == "" || version == nil {
			return nil, &client.UnexpectedReplyError{API: MethodCatalog.API, Method: MethodCatalog.Name, What: "a catalogue package lacks its id or version"}
		}

		e := CatalogEntry{
			ID:            *id,
			Version:       *version,
			Beta:          dsm.IsTrue(o.Bool("beta")),
			Size:          o.Int("size"),
			QuickInstall:  o.Bool("qinst") == nil || *o.Bool("qinst"),
			Paid:          o.Int("type") != nil && *o.Int("type") != 0,
			Source:        o.String("source"),
			InstallType:   o.String("install_type"),
			DependsOn:     keysOf(o, "deppkgs"),
			ConflictsWith: keysOf(o, "conflictpkgs"),
			raw:           o,
		}

		if n := o.String("dname"); n != nil {
			e.DisplayName = *n
		}

		out = append(out, e)
	}

	slices.SortFunc(out, func(a, b CatalogEntry) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}

// FindInCatalog returns the catalogue's package id, or found=false.
func FindInCatalog(ctx context.Context, c *client.Client, id string, beta bool) (CatalogEntry, bool, error) {
	entries, err := Catalog(ctx, c, beta)
	if err != nil {
		return CatalogEntry{}, false, err
	}

	for _, e := range entries {
		if e.ID == id {
			return e, true, nil
		}
	}

	return CatalogEntry{}, false, nil
}

// Queue is what installing a package takes, as DSM plans it.
type Queue struct {
	// Packages are installed in this order: dependencies first, the package
	// last.
	Packages []string
	// The packages DSM cannot install as asked: not in the catalogue,
	// conflicting ("a::b"), broken, or paused.
	Missing, Conflicts, Broken, Paused []string
}

// InstallQueue returns what installing e takes.
func InstallQueue(ctx context.Context, c *client.Client, e CatalogEntry) (Queue, error) {
	var data struct {
		Queue []struct {
			Pkg string `json:"pkg"`
		} `json:"queue"`
		NonExist   []string `json:"non_exist_pkgs"`
		Conflicted []string `json:"conflicted_pkgs"`
		Broken     []string `json:"broken_pkgs"`
		Paused     []string `json:"paused_pkgs"`
	}

	pkgs := []map[string]any{{"pkg": e.ID, "operation": "install", "version": e.Version, "beta": e.Beta}}
	if err := c.Call(ctx, MethodInstallQueue, client.Params{"pkgs": pkgs}, &data); err != nil {
		return Queue{}, err
	}

	if data.Queue == nil {
		return Queue{}, &client.UnexpectedReplyError{API: MethodInstallQueue.API, Method: MethodInstallQueue.Name, What: "the reply has no queue"}
	}

	q := Queue{Missing: data.NonExist, Conflicts: data.Conflicted, Broken: data.Broken, Paused: data.Paused}
	for _, item := range data.Queue {
		q.Packages = append(q.Packages, item.Pkg)
	}

	return q, nil
}

// Environment is what DSM reports before an install.
type Environment struct {
	// Occupied reports Package Center busy with another operation.
	Occupied bool
	// Volumes are the mount points packages can be installed on.
	Volumes []string
}

// CheckEnvironment asks DSM whether e can be installed now, and where.
func CheckEnvironment(ctx context.Context, c *client.Client, e CatalogEntry) (Environment, error) {
	field := func(key string) any {
		if raw, ok := e.raw[key]; ok {
			return raw
		}

		return nil
	}

	var data struct {
		Occupied *bool `json:"is_occupied"`
		Volumes  []struct {
			MountPoint string `json:"mount_point"`
		} `json:"volume_list"`
	}

	params := client.Params{
		"id":                      e.ID,
		"ver":                     e.Version,
		"size":                    field("size"),
		"blupgrade":               false,
		"install_type":            "",
		"install_on_cold_storage": false,
		"blCheckDep":              false,
		"deppkgs":                 field("deppkgs"),
		"depsers":                 field("depsers"),
		"conflictpkgs":            field("conflictpkgs"),
		"breakpkgs":               field("breakpkgs"),
		"replacepkgs":             field("replacepkgs"),
	}

	if err := c.Call(ctx, MethodInstallEnvironment, params, &data); err != nil {
		return Environment{}, err
	}

	if data.Occupied == nil {
		return Environment{}, &client.UnexpectedReplyError{API: MethodInstallEnvironment.API, Method: MethodInstallEnvironment.Name, What: "the reply has no is_occupied"}
	}

	env := Environment{Occupied: *data.Occupied}
	for _, v := range data.Volumes {
		env.Volumes = append(env.Volumes, v.MountPoint)
	}

	return env, nil
}

// Task is the state of an install task.
type Task struct {
	Finished bool
	// Success is DSM's verdict on a finished task, nil when it gave none.
	// DSM answers finished for a task it does not know, too, without a
	// verdict.
	Success *bool
	// Code is the task's error code, when DSM reports one.
	Code int
}

// Status returns the state of the install task id.
func Status(ctx context.Context, c *client.Client, id string) (Task, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodStatus, client.Params{"task_id": id}, &data); err != nil {
		return Task{}, err
	}

	finished := data.Bool("finished")
	if finished == nil {
		return Task{}, &client.UnexpectedReplyError{API: MethodStatus.API, Method: MethodStatus.Name, What: "the reply has no finished"}
	}

	task := Task{Finished: *finished, Success: data.Bool("success")}

	var failure dsm.Object
	if raw, ok := data["error"]; ok && json.Unmarshal(raw, &failure) == nil {
		if n := failure.Int("code"); n != nil {
			task.Code = int(*n)
		}
	}

	return task, nil
}

// Step is one step of an operation on installed packages.
type Step struct {
	Package   string
	Operation string
}

// Operations on installed packages.
const (
	OperationStart     = "start"
	OperationStop      = "stop"
	OperationUninstall = "uninstall"
)

// Steps returns the steps DSM takes for operation on p; more than one means
// other packages are started, stopped or uninstalled too.
func Steps(ctx context.Context, c *client.Client, p Package, operation string) ([]Step, error) {
	var data struct {
		Steps []struct {
			Pkg       string `json:"pkg"`
			Operation string `json:"operation"`
		} `json:"steps"`
	}

	ops := []map[string]any{{"pkg": p.ID, "version": p.Version, "beta": dsm.IsTrue(p.Beta), "operation": operation}}
	if err := c.Call(ctx, MethodOperationQueue, client.Params{"operations": ops}, &data); err != nil {
		return nil, err
	}

	if data.Steps == nil {
		return nil, &client.UnexpectedReplyError{API: MethodOperationQueue.API, Method: MethodOperationQueue.Name, What: "the reply has no steps"}
	}

	out := make([]Step, 0, len(data.Steps))
	for _, s := range data.Steps {
		out = append(out, Step{Package: s.Pkg, Operation: s.Operation})
	}

	return out, nil
}

// EULA is a package's licence agreement, as Package Center shows it before
// an install.
type EULA struct {
	Has     bool
	Content string
	Hash    string
}

// Eula returns the licence agreement of the catalogue's package id.
func Eula(ctx context.Context, c *client.Client, id string) (EULA, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodEula, client.Params{"package": id}, &data); err != nil {
		return EULA{}, err
	}

	has := data.Bool("has_eula")
	if has == nil {
		return EULA{}, &client.UnexpectedReplyError{API: MethodEula.API, Method: MethodEula.Name, What: "the reply has no has_eula"}
	}

	e := EULA{Has: *has}
	if s := data.String("content"); s != nil {
		e.Content = *s
	}

	if s := data.String("content_hash"); s != nil {
		e.Hash = *s
	}

	return e, nil
}

// AutoUpdate is Package Center's automatic-update policy (Package Center >
// Settings > Auto-update).
type AutoUpdate string

// The policies. DSM keeps a policy in three keys, which decide it in this
// order: enable_autoupdate, autoupdateall, autoupdateimportant.
const (
	// AutoUpdateOff is "Disable auto-update".
	AutoUpdateOff AutoUpdate = "off"
	// AutoUpdateImportant updates every package to its important versions.
	AutoUpdateImportant AutoUpdate = "important"
	// AutoUpdateAll updates every package to its latest version.
	AutoUpdateAll AutoUpdate = "all"
	// AutoUpdateCustom updates the packages chosen one by one. Writing it
	// turns automatic updates on and leaves the choices, which the provider
	// never sends, as DSM holds them.
	AutoUpdateCustom AutoUpdate = "custom"
)

// Settings are Package Center's settings the provider manages.
type Settings struct {
	// NotifyOnDesktop is DSM's enable_dsm: Package Center's notifications on
	// the DSM desktop.
	NotifyOnDesktop bool
	// AutoUpdate is the automatic-update policy; empty when DSM does not
	// report enable_autoupdate.
	AutoUpdate AutoUpdate
}

// GetSettings reads Package Center's settings.
func GetSettings(ctx context.Context, c *client.Client) (Settings, error) {
	var data struct {
		EnableDSM        *bool `json:"enable_dsm"`
		EnableAutoUpdate *bool `json:"enable_autoupdate"`
		All              *bool `json:"autoupdateall"`
		Important        *bool `json:"autoupdateimportant"`
	}

	if err := c.Call(ctx, MethodSettings, client.Params{"option": ""}, &data); err != nil {
		return Settings{}, err
	}

	if data.EnableDSM == nil {
		return Settings{}, &client.UnexpectedReplyError{API: MethodSettings.API, Method: MethodSettings.Name, What: "the reply has no enable_dsm"}
	}

	s := Settings{NotifyOnDesktop: *data.EnableDSM}

	switch {
	case data.EnableAutoUpdate == nil:
	case !*data.EnableAutoUpdate:
		s.AutoUpdate = AutoUpdateOff
	case dsm.IsTrue(data.All):
		s.AutoUpdate = AutoUpdateAll
	case dsm.IsTrue(data.Important):
		s.AutoUpdate = AutoUpdateImportant
	default:
		s.AutoUpdate = AutoUpdateCustom
	}

	return s, nil
}

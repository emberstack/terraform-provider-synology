package pkgcenter

import (
	"context"
	"fmt"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Feasibility checks DSM runs before an operation.
const (
	CheckInstall   = "install_check"
	CheckStart     = "start_check"
	CheckStop      = "stop_check"
	CheckUninstall = "uninstall_check"
)

// Feasible asks DSM whether the operation check (CheckInstall, ...) may run
// on ids. A refusal answers CodeNotFeasible.
func Feasible(ctx context.Context, c *client.Client, check string, ids ...string) error {
	return c.Call(ctx, MethodCheck, client.Params{"type": check, "packages": ids}, nil)
}

// InstallError is an install DSM refused inside a successful reply: a
// negative progress with a code.
type InstallError struct {
	Package string
	Code    int
}

func (e *InstallError) Error() string {
	if meaning, ok := codes[e.Code]; ok {
		return fmt.Sprintf("DSM refused to install package %q: DSM error %d (%s)", e.Package, e.Code, meaning)
	}

	return fmt.Sprintf("DSM refused to install package %q: DSM error %d", e.Package, e.Code)
}

// SafeError marks the message as free of secrets.
func (e *InstallError) SafeError() {}

// Install starts installing the catalogue's package id on volume, the quick
// way: DSM downloads and installs it by itself. It returns the task id to
// follow with Status. run starts the package once installed.
func Install(ctx context.Context, c *client.Client, id, volume string, run bool) (string, error) {
	var data dsm.Object

	err := c.Call(ctx, MethodInstall, client.Params{
		"name":              id,
		"blqinst":           true,
		"volume_path":       volume,
		"is_syno":           true,
		"beta":              false,
		"installrunpackage": run,
	}, &data)
	if err != nil {
		return "", err
	}

	if p := data.Int("progress"); p != nil && *p < 0 {
		code := 0
		if n := data.Int("code"); n != nil {
			code = int(*n)
		}

		return "", &InstallError{Package: id, Code: code}
	}

	task := data.String("taskid")
	if task == nil || *task == "" {
		return "", &client.UnexpectedReplyError{API: MethodInstall.API, Method: MethodInstall.Name, What: "the reply has no task id"}
	}

	return *task, nil
}

// Start starts the installed package p.
func Start(ctx context.Context, c *client.Client, p Package) error {
	apps := p.Apps()
	if apps == nil {
		apps = []string{}
	}

	return c.Call(ctx, MethodStart, client.Params{"id": p.ID, "dsm_apps": apps}, nil)
}

// Stop stops the installed package p.
func Stop(ctx context.Context, c *client.Client, p Package) error {
	return c.Call(ctx, MethodStop, client.Params{"id": p.ID}, nil)
}

// Uninstall uninstalls the installed package p, as Package Center does for a
// package without an uninstall wizard.
func Uninstall(ctx context.Context, c *client.Client, p Package) error {
	return c.Call(ctx, MethodUninstall, client.Params{"id": p.ID, "dsm_apps": p.DSMApps}, nil)
}

// SettingsChange is a write of Package Center's settings. A nil
// NotifyOnDesktop and an empty AutoUpdate are not sent.
type SettingsChange struct {
	NotifyOnDesktop *bool
	AutoUpdate      AutoUpdate
}

// autoUpdateKeys are the keys Package Center's Auto-update tab sends for a
// policy: enable_autoupdate, autoupdateall, autoupdateimportant.
var autoUpdateKeys = map[AutoUpdate][3]bool{
	AutoUpdateOff:       {false, false, false},
	AutoUpdateImportant: {true, false, true},
	AutoUpdateAll:       {true, true, false},
}

// SetSettings sends the settings ch carries, and nothing else: never the
// update channel, the email notifications or per-package policies.
func SetSettings(ctx context.Context, c *client.Client, ch SettingsChange) error {
	params := client.Params{}

	if ch.NotifyOnDesktop != nil {
		params["enable_dsm"] = *ch.NotifyOnDesktop
	}

	if ch.AutoUpdate != "" {
		keys, ok := autoUpdateKeys[ch.AutoUpdate]
		if !ok {
			return fmt.Errorf("pkgcenter: the automatic-update policy %q cannot be written", ch.AutoUpdate)
		}

		params["enable_autoupdate"], params["autoupdateall"], params["autoupdateimportant"] = keys[0], keys[1], keys[2]
	}

	if len(params) == 0 {
		return nil
	}

	return c.Call(ctx, MethodSetSettings, params, nil)
}

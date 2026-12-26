package pkgcenter

import (
	"context"
	"fmt"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The feasibility checks DSM runs before an operation.
const (
	FeasibilityInstall   = "install_check"
	FeasibilityStart     = "start_check"
	FeasibilityStop      = "stop_check"
	FeasibilityUninstall = "uninstall_check"
)

// Feasible asks DSM whether an operation may run on ids; check is
// FeasibilityInstall or another of these. A refusal answers CodeNotFeasible.
func Feasible(ctx context.Context, c *client.Client, check string, ids ...string) error {
	return c.Call(ctx, MethodFeasibility, client.Params{"type": check, "packages": ids}, nil)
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

// Install starts installing e on volume, the quick way: DSM downloads and
// installs it by itself. It returns the task id to follow with Status. run
// starts the package once installed.
func Install(ctx context.Context, c *client.Client, e CatalogEntry, volume string, run bool) (string, error) {
	var data dsm.Object

	err := c.Call(ctx, MethodInstall, client.Params{
		"name":              e.ID,
		"blqinst":           true,
		"volume_path":       volume,
		"is_syno":           e.FromSynology(),
		"beta":              e.Beta,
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

		return "", &InstallError{Package: e.ID, Code: code}
	}

	task := data.String("taskid")
	if task == nil || *task == "" {
		return "", &client.UnexpectedReplyError{API: MethodInstall.API, Method: MethodInstall.Name, What: "the reply has no task id"}
	}

	return *task, nil
}

// untilDeadline is m allowed to take as long as ctx has left, when that is
// longer than m's own timeout: DSM answers a start, stop or uninstall only when
// it is done, and the caller decides how long that may take.
func untilDeadline(ctx context.Context, m client.Method) client.Method {
	if deadline, ok := ctx.Deadline(); ok {
		m.Timeout = max(m.Timeout, time.Until(deadline))
	}

	return m
}

// Start starts the installed package p.
func Start(ctx context.Context, c *client.Client, p Package) error {
	return c.Call(ctx, untilDeadline(ctx, MethodStart), client.Params{"id": p.ID, "dsm_apps": p.Apps()}, nil)
}

// Stop stops the installed package p.
func Stop(ctx context.Context, c *client.Client, p Package) error {
	return c.Call(ctx, untilDeadline(ctx, MethodStop), client.Params{"id": p.ID}, nil)
}

// Uninstall uninstalls the installed package p, as Package Center does for a
// package without an uninstall wizard.
func Uninstall(ctx context.Context, c *client.Client, p Package) error {
	return c.Call(ctx, untilDeadline(ctx, MethodUninstall), client.Params{"id": p.ID, "dsm_apps": p.DSMApps}, nil)
}

// SettingsChange is a write of Package Center's settings. A nil
// NotifyOnDesktop and an empty AutoUpdate are not sent.
type SettingsChange struct {
	NotifyOnDesktop *bool
	AutoUpdate      AutoUpdate
}

// autoUpdateKeys are the keys Package Center's Auto-update tab sends for a
// policy: enable_autoupdate, autoupdateall, autoupdateimportant. Custom's are
// the ones DSM reports it with; what else that write does was not recorded.
var autoUpdateKeys = map[AutoUpdate][3]bool{
	AutoUpdateOff:       {false, false, false},
	AutoUpdateImportant: {true, false, true},
	AutoUpdateAll:       {true, true, false},
	AutoUpdateCustom:    {true, false, false},
}

// SetSettings sends the settings ch carries, and nothing else: never the
// update channel, the email notifications or per-package update choices.
func SetSettings(ctx context.Context, c *client.Client, ch SettingsChange) error {
	params := client.Params{}

	if ch.NotifyOnDesktop != nil {
		params["enable_dsm"] = *ch.NotifyOnDesktop
	}

	if ch.AutoUpdate != "" {
		keys, ok := autoUpdateKeys[ch.AutoUpdate]
		if !ok {
			return &client.RequestError{
				API: MethodSetSettings.API, Method: MethodSetSettings.Name, What: fmt.Sprintf("unknown automatic-update policy %q", ch.AutoUpdate),
			}
		}

		params["enable_autoupdate"], params["autoupdateall"], params["autoupdateimportant"] = keys[0], keys[1], keys[2]
	}

	if len(params) == 0 {
		return nil
	}

	return c.Call(ctx, MethodSetSettings, params, nil)
}

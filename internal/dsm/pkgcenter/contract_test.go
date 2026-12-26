package pkgcenter_test

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	testPackage = acctest.TestPackage
	// conflicting is the catalogue package PDF Viewer conflicts with.
	conflicting = "DocumentViewer"
	// waitBudget bounds how long the contract waits for DSM to install,
	// start, stop or uninstall the test package.
	waitBudget = 10 * time.Minute
)

// waitFor reads the test package until done reports it, and returns the
// last read.
func waitFor(t *testing.T, c *client.Client, what string, done func(pkgcenter.Package, bool) bool) pkgcenter.Package {
	t.Helper()

	var last pkgcenter.Package

	ok, err := kit.Converge(context.Background(), waitBudget, func(ctx context.Context) (bool, error) {
		p, found, err := pkgcenter.Find(ctx, c, testPackage)
		if err != nil {
			return false, err
		}

		last = p

		return done(p, found), nil
	})
	if err != nil || !ok {
		t.Fatalf("waiting for the package to be %s: %v (last status %s)", what, err, dsmtest.Str(last.Status))
	}

	return last
}

// contract is how Package Center answers the calls the provider makes, with
// the test package, which must not be installed when it starts.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	installed, err := pkgcenter.List(ctx, c)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(installed) == 0 || slices.ContainsFunc(installed, func(p pkgcenter.Package) bool { return p.ID == testPackage }) {
		t.Fatalf("list answered %d packages, with the test package; want others, without it", len(installed))
	}

	for _, p := range installed {
		if p.DisplayName == "" || p.Status == nil || p.Startable == nil || p.InstallType == nil || p.Path == nil || p.CanUninstall == nil {
			t.Errorf("list answered %+v; want status, startable, install_type, installed_info and ctl_uninstall", p)
		}

		if p.System() && p.Volume() != "" {
			t.Errorf("system package %s lies on volume %s", p.ID, p.Volume())
		}
	}

	catalogue, err := pkgcenter.Catalog(ctx, c, false)
	if err != nil {
		t.Fatalf("catalogue: %v", err)
	}

	i := slices.IndexFunc(catalogue, func(e pkgcenter.CatalogEntry) bool { return e.ID == testPackage })
	if i < 0 {
		t.Fatalf("the catalogue of %d packages lacks %s", len(catalogue), testPackage)
	}

	entry := catalogue[i]
	if !entry.QuickInstall || entry.Paid || entry.Beta || dsmtest.Str(entry.Source) != "syno" || !entry.FromSynology() || entry.DisplayName == "" ||
		len(entry.DependsOn) != 0 || !slices.Contains(entry.ConflictsWith, conflicting) {
		t.Errorf("catalogue entry = %+v", entry)
	}

	if _, err := pkgcenter.Catalog(ctx, c, true); err != nil {
		t.Errorf("beta catalogue: %v", err)
	}

	if e, err := pkgcenter.Eula(ctx, c, testPackage); err != nil || e.Has || e.Content != "" || e.Hash != "" {
		t.Errorf("eula = %+v, %v; want none", e, err)
	}

	if q, err := pkgcenter.InstallQueue(ctx, c, entry); err != nil || !slices.Equal(q.Packages, []string{testPackage}) ||
		len(q.Missing)+len(q.Conflicts)+len(q.Broken)+len(q.Paused) != 0 {
		t.Errorf("install queue = %+v, %v; want the package alone", q, err)
	}

	env, err := pkgcenter.CheckEnvironment(ctx, c, entry)
	if err != nil || env.Occupied || len(env.Volumes) == 0 {
		t.Fatalf("check = %+v, %v; want a free Package Center and a volume", env, err)
	}

	volume := env.Volumes[0]

	if task, err := pkgcenter.Status(ctx, c, "@SYNOPKG_DOWNLOAD_"+dsmtest.Prefix+"none"); err != nil || !task.Finished {
		t.Errorf("status of an unknown task = %+v, %v; want finished", task, err)
	}

	// install installs the test package, started or not, and returns it once
	// DSM is done.
	install := func(run bool) pkgcenter.Package {
		t.Helper()

		if err := pkgcenter.Feasible(ctx, c, pkgcenter.FeasibilityInstall, testPackage); err != nil {
			t.Fatalf("install check: %v", err)
		}

		task, err := pkgcenter.Install(ctx, c, entry, volume, run)
		if err != nil {
			t.Fatalf("install: %v", err)
		}

		finished, err := kit.Converge(ctx, waitBudget, func(ctx context.Context) (bool, error) {
			s, err := pkgcenter.Status(ctx, c, task)
			if err == nil && s.Finished && (s.Success == nil || !*s.Success || s.Code != 0) {
				t.Errorf("the finished install task reports success %v, code %d", s.Success, s.Code)
			}

			return err == nil && s.Finished, err
		})
		if err != nil || !finished {
			t.Fatalf("install task did not finish: %v", err)
		}

		p := waitFor(t, c, "installed", func(p pkgcenter.Package, found bool) bool { return found && !p.Busy() })
		if p.Volume() != volume || p.System() || !dsmtest.True(p.Startable) || !dsmtest.True(p.CanUninstall) ||
			dsmtest.True(p.UninstallPages) || p.Faulty() || p.Version != entry.Version {
			t.Errorf("installed package = %+v (status %s, path %s)", p, dsmtest.Str(p.Status), dsmtest.Str(p.Path))
		}

		c.ReloadAPIs()

		return p
	}

	uninstall := func(p pkgcenter.Package) {
		t.Helper()

		if steps, err := pkgcenter.Steps(ctx, c, p, pkgcenter.OperationUninstall); err != nil || len(steps) != 1 || steps[0].Package != testPackage {
			t.Errorf("uninstall steps = %+v, %v; want the package alone", steps, err)
		}

		if err := pkgcenter.Feasible(ctx, c, pkgcenter.FeasibilityUninstall, testPackage); err != nil {
			t.Fatalf("uninstall check: %v", err)
		}

		if err := pkgcenter.Uninstall(ctx, c, p); err != nil {
			t.Fatalf("uninstall: %v", err)
		}

		waitFor(t, c, "uninstalled", func(_ pkgcenter.Package, found bool) bool { return !found })
		c.ReloadAPIs()
	}

	// Installed without installrunpackage, the package stays stopped.
	p := install(false)
	if !p.StatusIs(pkgcenter.StatusStopped) {
		t.Errorf("installed without running, the package reads %s", dsmtest.Str(p.Status))
	}

	for _, op := range []struct {
		operation, check string
		run              func(context.Context, *client.Client, pkgcenter.Package) error
		status           string
	}{
		{pkgcenter.OperationStart, pkgcenter.FeasibilityStart, pkgcenter.Start, pkgcenter.StatusRunning},
		{pkgcenter.OperationStop, pkgcenter.FeasibilityStop, pkgcenter.Stop, pkgcenter.StatusStopped},
	} {
		if steps, err := pkgcenter.Steps(ctx, c, p, op.operation); err != nil || len(steps) != 1 || steps[0].Package != testPackage || steps[0].Operation != op.operation {
			t.Errorf("%s steps = %+v, %v; want the package alone", op.operation, steps, err)
		}

		if err := pkgcenter.Feasible(ctx, c, op.check, testPackage); err != nil {
			t.Fatalf("%s: %v", op.check, err)
		}

		if err := op.run(ctx, c, p); err != nil {
			t.Fatalf("%s: %v", op.operation, err)
		}

		p = waitFor(t, c, op.status, func(p pkgcenter.Package, found bool) bool { return found && p.StatusIs(op.status) })
	}

	uninstall(p)

	// Installed with installrunpackage, it runs.
	p = install(true)
	if !p.Running() {
		t.Errorf("installed to run, the package reads %s", dsmtest.Str(p.Status))
	}

	uninstall(p)

	// An uninstall of a package that is not installed succeeds, unlike what
	// CodeNotInstalled's text suggests.
	if err := pkgcenter.Uninstall(ctx, c, p); err != nil {
		t.Errorf("uninstall of a package that is not installed answered %v", err)
	}
}

// autoUpdateKeys are the keys SetSettings sends for each policy, in the order
// enable_autoupdate, autoupdateall, autoupdateimportant.
var autoUpdateKeys = map[pkgcenter.AutoUpdate][3]bool{
	pkgcenter.AutoUpdateOff:       {false, false, false},
	pkgcenter.AutoUpdateImportant: {true, false, true},
	pkgcenter.AutoUpdateAll:       {true, true, false},
}

// settingsContract is how Package Center's settings answer: set changes the
// keys it is sent and keeps every other, and each automatic-update policy
// reads back as written. It ends with DSM's settings as it found them, as far
// as the provider can write them.
func settingsContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	// read reads every setting but the keys given and what DSM computes.
	read := func(without ...string) map[string]any {
		t.Helper()

		var all map[string]any
		if err := c.Call(ctx, pkgcenter.MethodSettings, client.Params{"option": ""}, &all); err != nil {
			t.Fatalf("get: %v", err)
		}

		for _, k := range append([]string{"volume_list", "volume_count", "volume_status"}, without...) {
			delete(all, k)
		}

		return all
	}

	before, err := pkgcenter.GetSettings(ctx, c)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}

	kept := read("enable_dsm")

	for _, want := range []bool{!before.NotifyOnDesktop, before.NotifyOnDesktop} {
		if err := pkgcenter.SetSettings(ctx, c, pkgcenter.SettingsChange{NotifyOnDesktop: &want}); err != nil {
			t.Fatalf("set notify_on_desktop: %v", err)
		}

		if s, err := pkgcenter.GetSettings(ctx, c); err != nil || s.NotifyOnDesktop != want {
			t.Errorf("after set, settings = %+v, %v; want notify_on_desktop %v", s, err, want)
		}

		if now := read("enable_dsm"); !reflect.DeepEqual(now, kept) {
			t.Errorf("set changed settings it was not sent: %v, before %v", now, kept)
		}
	}

	// Each policy reads back as itself, with its keys stored as sent, except
	// that off keeps autoupdateimportant as it was: false after all, true
	// after important. Every other setting stays.
	autoUpdate := []string{"enable_autoupdate", "autoupdateall", "autoupdateimportant"}
	unsent := append([]string{"enable_dsm"}, autoUpdate...)
	kept = read(unsent...)

	for _, want := range []pkgcenter.AutoUpdate{pkgcenter.AutoUpdateAll, pkgcenter.AutoUpdateOff, pkgcenter.AutoUpdateImportant, before.AutoUpdate} {
		keys := autoUpdateKeys[want]
		if want == pkgcenter.AutoUpdateOff {
			important, _ := read()[autoUpdate[2]].(bool)
			keys[2] = important
		}

		if err := pkgcenter.SetSettings(ctx, c, pkgcenter.SettingsChange{AutoUpdate: want}); err != nil {
			t.Fatalf("set auto_update %q: %v", want, err)
		}

		if s, err := pkgcenter.GetSettings(ctx, c); err != nil || s.AutoUpdate != want || s.NotifyOnDesktop != before.NotifyOnDesktop {
			t.Errorf("after set, settings = %+v, %v; want auto_update %q", s, err, want)
		}

		all := read()
		if got := [3]any{all[autoUpdate[0]], all[autoUpdate[1]], all[autoUpdate[2]]}; got != [3]any{keys[0], keys[1], keys[2]} {
			t.Errorf("after set auto_update %q, DSM shows %v = %v, want %v", want, autoUpdate, got, keys)
		}

		if now := read(unsent...); !reflect.DeepEqual(now, kept) {
			t.Errorf("set changed settings it was not sent: %v, before %v", now, kept)
		}
	}
}

// contractClient is dsmtest.FakeClient with the test package in the write
// allow-list.
func contractClient(t *testing.T, f *dsmfake.Fake) (*client.Client, string) {
	t.Helper()

	dir := t.TempDir()

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		ShapeDir:           dir,
		WritePrefix:        dsmtest.Prefix,
		WriteSettings:      true,
		WriteAllow:         map[string][]string{pkgcenter.AllowClass: {testPackage}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c, dir
}

func TestPkgCenterContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := contractClient(t, f)

	contract(t, c)
	settingsContract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Package")
}

func TestAccPkgCenterContract(t *testing.T) {
	c, _ := acctest.Setup(t)
	acctest.SetupPackage(t, c, testPackage, conflicting)

	contract(t, c)
}

func TestAccPkgCenterSettingsContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.PackageCenterSnapshot(t, c)

	settingsContract(t, c)
}

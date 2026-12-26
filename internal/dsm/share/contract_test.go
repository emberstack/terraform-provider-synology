package share_test

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.Share and SYNO.Core.Share.Permission answer the
// calls the provider makes, including the refusals it relies on.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	name, missing := dsmtest.Prefix+token, dsmtest.Prefix+token+"-missing"

	settings := share.Settings{Volume: volume, Description: "contract", RecycleBin: true}
	if err := share.Create(ctx, c, name, settings); err != nil {
		t.Fatalf("create: %v", err)
	}

	sh, found, err := share.Find(ctx, c, name)
	if err != nil || !found || sh.UUID == nil || !settings.Matches(sh) {
		t.Fatalf("after create, find = %+v, %v, %v", sh, found, err)
	}

	if err := share.Create(ctx, c, name, settings); client.ErrorCode(err) != share.CodeExists {
		t.Errorf("a duplicate create answered %v, want code %d", err, share.CodeExists)
	}

	settings.Description, settings.Hidden = "changed", true
	if err := share.Set(ctx, c, name, settings); err != nil {
		t.Errorf("set: %v", err)
	}

	// A set keeps every field it leaves out.
	partial := map[string]any{"name": name, "vol_path": volume, "desc": "partial"}
	if err := c.Call(ctx, share.MethodSet, client.Params{"name": name, "shareinfo": partial}, nil); err != nil {
		t.Errorf("set of the description only: %v", err)
	}

	if sh, _, err := share.Find(ctx, c, name); err != nil || dsmtest.Str(sh.Description) != "partial" || !dsmtest.True(sh.Hidden) || !dsmtest.True(sh.RecycleBin) {
		t.Errorf("after a partial set, find = %+v, %v; want the other settings kept", sh, err)
	}

	noVolume := map[string]any{"name": name, "desc": "no volume"}
	if err := c.Call(ctx, share.MethodSet, client.Params{"name": name, "shareinfo": noVolume}, nil); client.ErrorCode(err) != share.CodeVolumeRequired {
		t.Errorf("a set without vol_path answered %v, want code %d", err, share.CodeVolumeRequired)
	}

	long := settings
	long.Description = strings.Repeat("d", share.MaxDescription+1)
	if err := share.Set(ctx, c, name, long); client.ErrorCode(err) != share.CodeRefused {
		t.Errorf("a set with a %d-character description answered %v, want code %d", share.MaxDescription+1, err, share.CodeRefused)
	}

	if err := share.Set(ctx, c, missing, settings); client.ErrorCode(err) != share.CodeNotFound {
		t.Errorf("a set of a missing shared folder answered %v, want code %d", err, share.CodeNotFound)
	}

	permissionContract(t, c, name, missing)
	settingsContract(t, c, name, volume)
	extrasContract(t, c, name, missing, volume)

	if err := share.Delete(ctx, c, missing); client.ErrorCode(err) != share.CodeNotFound {
		t.Errorf("a delete of a missing shared folder answered %v, want code %d", err, share.CodeNotFound)
	}

	if err := share.Delete(ctx, c, name); err != nil {
		t.Errorf("delete: %v", err)
	}

	if _, found, err := share.Find(ctx, c, name); err != nil || found {
		t.Errorf("after delete, found = %v, %v", found, err)
	}
}

// permissionContract covers SYNO.Core.Share.Permission on the new shared
// folder name, with a user and a group of its own.
func permissionContract(t *testing.T, c *client.Client, name, missing string) {
	t.Helper()

	ctx := context.Background()
	usr, grp := name+"-u", name+"-g"

	if err := user.Create(ctx, c, usr, user.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	if err := group.Create(ctx, c, grp, ""); err != nil {
		t.Fatalf("create group: %v", err)
	}

	perms, err := share.ReadPermissions(ctx, c, name)
	if err != nil {
		t.Fatalf("list permissions: %v", err)
	}

	// A new shared folder starts with administrators read_write only.
	if users, groups := perms.Explicit(share.LocalUser), perms.Explicit(share.LocalGroup); len(users) != 0 ||
		!maps.Equal(groups, share.Grants{"administrators": share.AccessReadWrite}) {
		t.Errorf("a new shared folder has users %v and groups %v", users, groups)
	}

	desired := map[share.PrincipalType]share.Grants{
		share.LocalUser:  {usr: share.AccessReadOnly},
		share.LocalGroup: {"administrators": share.AccessReadWrite, grp: share.AccessDeny},
	}

	for _, step := range share.PlanPermissions(perms, desired) {
		if err := share.WritePermissions(ctx, c, name, perms, step); err != nil {
			t.Fatalf("set permissions: %v", err)
		}

		perms = perms.Applied(step)
	}

	// set merges: only changed rows were sent, and administrators kept its
	// access.
	if got, err := share.ReadPermissions(ctx, c, name); err != nil || !got.Equal(desired) {
		t.Errorf("after set, permissions = %+v, %v", got, err)
	}

	row := map[string]any{"name": name + "-nobody", "is_readonly": true, "is_writable": false, "is_deny": false, "is_custom": false, "is_admin": false}
	setRow := func(folder string) error {
		return c.Call(ctx, share.MethodPermissionSet, client.Params{"name": folder, "user_group_type": string(share.LocalUser), "permissions": []any{row}}, nil)
	}

	if err := setRow(name); client.ErrorCode(err) != share.CodeRefused {
		t.Errorf("a set naming a missing user answered %v, want code %d", err, share.CodeRefused)
	}

	if _, err := share.ReadPermissions(ctx, c, missing); client.ErrorCode(err) != share.CodeNotFound {
		t.Errorf("a list for a missing shared folder answered %v, want code %d", err, share.CodeNotFound)
	}

	if err := setRow(missing); client.ErrorCode(err) != share.CodeNotFound {
		t.Errorf("a set for a missing shared folder answered %v, want code %d", err, share.CodeNotFound)
	}

	if err := user.Delete(ctx, c, usr); err != nil {
		t.Errorf("delete user: %v", err)
	}

	if err := group.Delete(ctx, c, grp); err != nil {
		t.Errorf("delete group: %v", err)
	}
}

// settingsContract covers the optional settings and the volume list.
func settingsContract(t *testing.T, c *client.Client, name, volume string) {
	t.Helper()

	ctx := context.Background()

	v, found, err := storage.FindVolume(ctx, c, volume)
	if err != nil || !found || !v.Btrfs() || dsmtest.Str(v.Status) != "normal" || dsmtest.True(v.ReadOnly) || dsmtest.True(v.Crashed) || v.SizeMB() <= 0 {
		t.Fatalf("volume %s: %+v, %v, %v; the contract needs a healthy btrfs volume", volume, v, found, err)
	}

	if _, found, err := storage.FindVolume(ctx, c, "/volume99"); err != nil || found {
		t.Errorf("a missing volume: found %v, %v", found, err)
	}

	// DSM refuses a shared folder on a volume it does not have with its
	// generic code.
	if err := share.Create(ctx, c, name+"-novol", share.Settings{Volume: "/volume99"}); client.ErrorCode(err) != share.CodeRefused {
		t.Errorf("a create on a missing volume answered %v, want code %d", err, share.CodeRefused)
	}

	yes, no, quota := true, false, int64(1024)
	created := name + "-opt"

	// Created with copy-on-write and compression on, hidden unreadable
	// entries and a quota in MB.
	settings := share.Settings{Volume: volume, RecycleBin: true, HideUnreadable: &yes, CopyOnWrite: &yes, Compression: &yes, QuotaMB: &quota}
	if err := share.Create(ctx, c, created, settings); err != nil {
		t.Fatalf("create with settings: %v", err)
	}

	settled := func(s share.Settings) {
		t.Helper()

		var sh share.Share

		ok, err := kitConverge(ctx, func(ctx context.Context) (bool, error) {
			got, found, err := share.Find(ctx, c, created)
			sh = got

			return found && s.Settled(got), err
		})
		if err != nil || !ok {
			t.Errorf("DSM shows %+v, want %+v settled (%v)", sh, s, err)
		}
	}

	settled(settings)

	// Compression and copy-on-write change in place, each as a background task;
	// a quota of 0 removes it.
	quota = 0
	settings.Compression, settings.HideUnreadable = &no, &no
	if err := share.Set(ctx, c, created, share.Settings{Volume: volume, RecycleBin: true, HideUnreadable: &no, Compression: &no, QuotaMB: &quota}); err != nil {
		t.Errorf("set compression off: %v", err)
	}

	settled(settings)

	settings.CopyOnWrite = &no
	if err := share.Set(ctx, c, created, share.Settings{Volume: volume, RecycleBin: true, CopyOnWrite: &no}); err != nil {
		t.Errorf("set copy-on-write off: %v", err)
	}

	settled(settings)

	settings.CopyOnWrite = &yes
	if err := share.Set(ctx, c, created, share.Settings{Volume: volume, RecycleBin: true, CopyOnWrite: &yes}); err != nil {
		t.Errorf("set copy-on-write on: %v", err)
	}

	settled(settings)

	settings.Compression = &yes
	if err := share.Set(ctx, c, created, share.Settings{Volume: volume, RecycleBin: true, Compression: &yes}); err != nil {
		t.Errorf("set compression on: %v", err)
	}

	settled(settings)

	// Compression without copy-on-write is refused.
	if err := share.Create(ctx, c, name+"-nocow", share.Settings{Volume: volume, CopyOnWrite: &no, Compression: &yes}); client.ErrorCode(err) != share.CodeRefused {
		t.Errorf("a create with compression and without copy-on-write answered %v, want code %d", err, share.CodeRefused)
	}

	if all, err := share.ListAll(ctx, c); err != nil || len(all) == 0 {
		t.Errorf("list with every field: %d, %v", len(all), err)
	}

	if err := share.Delete(ctx, c, created); err != nil {
		t.Errorf("delete: %v", err)
	}
}

// extrasContract covers the permission data, snapshots, the recycle bin and
// permission reports, on the contract's shared folder.
func extrasContract(t *testing.T, c *client.Client, name, missing, volume string) {
	t.Helper()

	ctx := context.Background()

	if groups, err := share.ReadPrincipalAccess(ctx, c, name, share.LocalGroup); err != nil || len(groups) == 0 {
		t.Errorf("permissions with effective access: %v, %v", groups, err)
	} else {
		for _, g := range groups {
			// DSM answers inherit - for every group.
			if g.Name == "administrators" && (g.Access != share.AccessReadWrite || g.Effective == nil || *g.Effective != "-") {
				t.Errorf("administrators: %+v, want read_write and inherit -", g)
			}
		}
	}

	if _, err := share.ReadPrincipalAccess(ctx, c, missing, share.LocalUser); client.ErrorCode(err) != share.CodeNotFound {
		t.Errorf("permissions of a missing shared folder answered %v, want code %d", err, share.CodeNotFound)
	}

	if snaps, err := share.Snapshots(ctx, c, name); err != nil || len(snaps) != 0 {
		t.Errorf("snapshots of a new shared folder: %v, %v", snaps, err)
	}

	if got, err := share.ReadSnapshotSettings(ctx, c, name); err != nil || got.Browsing == nil || got.LocalTime == nil {
		t.Errorf("snapshot settings: %+v, %v", got, err)
	}

	if _, err := share.Snapshots(ctx, c, missing); client.ErrorCode(err) != share.CodeNotFound {
		t.Errorf("snapshots of a missing shared folder answered %v, want code %d", err, share.CodeNotFound)
	}

	if _, err := share.ReadSnapshotSettings(ctx, c, missing); client.ErrorCode(err) != share.CodeNotFound {
		t.Errorf("snapshot settings of a missing shared folder answered %v, want code %d", err, share.CodeNotFound)
	}

	if err := share.EmptyRecycleBin(ctx, c, name); err != nil {
		t.Errorf("empty the recycle bin: %v", err)
	}

	if ok, err := kitConverge(ctx, func(ctx context.Context) (bool, error) {
		cleaning, err := share.RecycleBinCleaning(ctx, c)
		return !cleaning, err
	}); err != nil || !ok {
		t.Errorf("the recycle bin cleanup did not end: %v", err)
	}

	task, err := share.ExportReport(ctx, c, []string{volume + "/" + name + "/*"}, volume+"/"+name, name)
	if err != nil {
		t.Fatalf("export a permission report: %v", err)
	}

	if ok, err := kitConverge(ctx, func(ctx context.Context) (bool, error) {
		s, err := share.ReportStatus(ctx, c, task.ID)
		return s.Done && s.Written, err
	}); err != nil || !ok {
		t.Errorf("the report did not finish: %v, %v", ok, err)
	}

	if err := share.StopReport(ctx, c, task); err != nil {
		t.Errorf("stop the report task: %v", err)
	}

	// A save folder that does not exist starts a task that fails.
	failed, err := share.ExportReport(ctx, c, []string{volume + "/" + name + "/*"}, volume+"/"+name+"/missing", name)
	if err != nil {
		t.Fatalf("export a permission report into a missing folder: %v", err)
	}

	if ok, err := kitConverge(ctx, func(ctx context.Context) (bool, error) {
		s, err := share.ReportStatus(ctx, c, failed.ID)
		return s.Done || err != nil, nil
	}); !ok || err != nil {
		t.Errorf("the report into a missing folder did not end: %v", err)
	}

	if _, err := share.ReportStatus(ctx, c, failed.ID); client.ErrorCode(err) != share.CodeReportFailed {
		t.Errorf("the status of a report into a missing folder answered %v, want code %d", err, share.CodeReportFailed)
	}

	if err := share.StopReport(ctx, c, failed); err != nil {
		t.Errorf("stop the failed report task: %v", err)
	}

	if s, err := share.ReportStatus(ctx, c, failed.ID); err != nil || s.Status != "cancelled" || !s.Done || s.Written {
		t.Errorf("a stopped report reads %+v, %v; want cancelled, done, not written", s, err)
	}
}

// kitConverge polls check for up to a minute.
func kitConverge(ctx context.Context, check func(context.Context) (bool, error)) (bool, error) {
	return kit.Converge(ctx, time.Minute, check)
}

func TestShareContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Share.", "SYNO.Core.Storage.Volume.", "SYNO.Core.RecycleBin.")
}

func TestAccShareContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares, acctest.Users, acctest.Groups)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

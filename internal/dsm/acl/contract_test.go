package acl_test

import (
	"context"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func entry(ownerType, name string, deny bool, perms ...string) acl.Entry {
	e := acl.Entry{OwnerType: ownerType, OwnerName: name, Deny: deny, Permissions: map[string]bool{},
		ChildFiles: true, ChildFolders: true, ThisFolder: true, AllDescendants: true}
	for _, p := range perms {
		e.Permissions[p] = true
	}

	return e
}

// contract is how SYNO.Core.ACL answers the calls the provider makes, on a
// folder inside a shared folder of its own.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	name := dsmtest.Prefix + token
	usr := name + "-u"
	nas, real := "/"+name+"/acl", volume+"/"+name+"/acl"

	if err := share.Create(ctx, c, name, share.Settings{Volume: volume, RecycleBin: true}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if err := filestation.CreateFolder(ctx, c, nas, false); err != nil {
		t.Fatalf("create folder: %v", err)
	}

	if err := user.Create(ctx, c, usr, client.NewSecret("Tf#"+name+name), "", ""); err != nil {
		t.Fatalf("create user: %v", err)
	}

	// A shared folder's root has administrators as its one explicit entry;
	// a folder inside it inherits that entry and has none of its own.
	root, err := acl.Get(ctx, c, volume+"/"+name)
	if err != nil || len(root.Explicit()) != 1 || root.Explicit()[0].OwnerName != "administrators" || root.Inherited {
		t.Errorf("shared folder root ACL: %+v, %v", root, err)
	}

	got, err := acl.Get(ctx, c, real)
	if err != nil || len(got.Explicit()) != 0 || !got.Inherited || !got.IsACL || !got.Editable || len(got.Entries) == 0 {
		t.Errorf("new folder ACL: %+v, %v", got, err)
	}

	read := entry(acl.OwnerUser, usr, false, "read_data", "exe_file", "read_attr", "read_ext_attr", "read_perm")
	change := acl.Change{RealPath: real, NASPath: nas, Entries: []acl.Entry{read}, Inherit: true}

	if denied, err := acl.SelfDenied(ctx, c, change); err != nil || denied {
		t.Errorf("check_self_denied for a user entry: %v, %v", denied, err)
	}

	set(t, c, change)

	if got, err := acl.Get(ctx, c, real); err != nil || !acl.SameEntries(got.Explicit(), change.Entries) || !got.Inherited {
		t.Errorf("after set, ACL = %+v, %v", got, err)
	}

	// Explicit entries without inheritance, an everyone deny that does not
	// propagate among them.
	deny := entry(acl.OwnerEveryone, acl.EveryoneName, true, "write_data")
	deny.ChildFolders, deny.AllDescendants = false, false
	admins := entry(acl.OwnerGroup, "administrators", false, acl.Permissions...)
	change = acl.Change{RealPath: real, NASPath: nas, Entries: []acl.Entry{deny, admins}, Inherit: false}

	set(t, c, change)

	if got, err := acl.Get(ctx, c, real); err != nil || len(got.Explicit()) != 2 || got.Inherited {
		t.Errorf("after set without inheritance, ACL = %+v, %v", got, err)
	}

	// check_self_denied refuses a principal DSM does not have; set starts a
	// task for it, whose status answers the same code.
	unknown := acl.Change{RealPath: real, NASPath: nas, Entries: []acl.Entry{entry(acl.OwnerUser, name+"-nobody", false, "read_data")}, Inherit: true}
	if _, err := acl.SelfDenied(ctx, c, unknown); client.ErrorCode(err) != acl.CodeBadPrincipal {
		t.Errorf("check_self_denied naming a missing user answered %v, want code %d", err, acl.CodeBadPrincipal)
	}

	if id, err := acl.Set(ctx, c, unknown); err != nil || id == "" {
		t.Errorf("a set naming a missing user: task %q, %v", id, err)
	} else {
		if _, err := acl.TaskFinished(ctx, c, id); client.ErrorCode(err) != acl.CodeBadPrincipal {
			t.Errorf("the task of a set naming a missing user answered %v, want code %d", err, acl.CodeBadPrincipal)
		}

		if err := acl.StopTask(ctx, c, id); err != nil {
			t.Errorf("stop the failed task: %v", err)
		}
	}

	// An everyone deny of everything would lock the signed-in account out.
	lockout := acl.Change{RealPath: real, NASPath: nas, Entries: []acl.Entry{entry(acl.OwnerEveryone, acl.EveryoneName, true, acl.Permissions...)}}
	if denied, err := acl.SelfDenied(ctx, c, lockout); err != nil || !denied {
		t.Errorf("check_self_denied for an everyone deny: %v, %v", denied, err)
	}

	for p, code := range map[string]int{
		nas:                                acl.CodeBadPath,
		volume + "/" + name + "-missing/x": acl.CodeBadPath,
		volume + "/" + name + "/missing":   acl.CodeNoPath,
	} {
		if _, err := acl.Get(ctx, c, p); client.ErrorCode(err) != code {
			t.Errorf("get of %s answered %v, want code %d", p, err, code)
		}
	}

	missing := acl.Change{RealPath: volume + "/" + name + "/missing", NASPath: "/" + name + "/missing", Inherit: true}
	if _, err := acl.Set(ctx, c, missing); client.ErrorCode(err) != acl.CodeNoPath {
		t.Errorf("a set of a missing path answered %v, want code %d", err, acl.CodeNoPath)
	}

	if err := user.Delete(ctx, c, usr); err != nil {
		t.Errorf("delete user: %v", err)
	}

	if err := share.Delete(ctx, c, name); err != nil {
		t.Errorf("delete shared folder: %v", err)
	}
}

// set writes an ACL, waits for DSM's task to finish and ends it.
func set(t *testing.T, c *client.Client, ch acl.Change) {
	t.Helper()

	ctx := context.Background()

	id, err := acl.Set(ctx, c, ch)
	if err != nil || id == "" {
		t.Fatalf("set: task %q, %v", id, err)
	}

	done, err := kit.Converge(ctx, time.Minute, func(ctx context.Context) (bool, error) { return acl.TaskFinished(ctx, c, id) })
	if err != nil || !done {
		t.Fatalf("the set task did not finish: %v", err)
	}

	if err := acl.StopTask(ctx, c, id); err != nil {
		t.Errorf("stop the set task: %v", err)
	}
}

func TestACLContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.ACL.")
}

func TestAccACLContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares, acctest.Users)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

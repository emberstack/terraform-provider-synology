package nfsprivilege_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.FileServ.NFS.SharePrivilege answers the calls the
// provider makes, on a shared folder of its own. DSM takes and keeps the
// rules whether the NFS service runs or not, so the scenario leaves the
// service as it is.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	name, missing := dsmtest.Prefix+token, dsmtest.Prefix+token+"-missing"

	if err := share.Create(ctx, c, name, share.Settings{Volume: volume, RecycleBin: true}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if rules, err := nfsprivilege.Load(ctx, c, name); err != nil || len(rules) != 0 {
		t.Errorf("a new shared folder has rules %v, %v", rules, err)
	}

	open := nfsprivilege.Rule{Client: "192.0.2.0/24", Privilege: "rw", RootSquash: "root", Async: true, Sys: true}
	strict := nfsprivilege.Rule{
		Client: "*.example.com", Privilege: "ro", RootSquash: "all_guest", Insecure: true, CrossMount: true,
		Sys: true,
	}

	// save replaces the whole list and keeps its order; DSM keeps the same
	// client twice too.
	for _, want := range [][]nfsprivilege.Rule{{open, strict}, {strict, open}, {open, open}, {open}, {}} {
		if err := nfsprivilege.Save(ctx, c, name, want); err != nil {
			t.Fatalf("save %v: %v", want, err)
		}

		if got, err := nfsprivilege.Load(ctx, c, name); err != nil || !nfsprivilege.Equal(got, want) {
			t.Errorf("after saving %v, load = %v, %v", want, got, err)
		}
	}

	if _, err := nfsprivilege.Load(ctx, c, missing); client.ErrorCode(err) != nfsprivilege.CodeNoShare {
		t.Errorf("a load for a missing shared folder answered %v, want code %d", err, nfsprivilege.CodeNoShare)
	}

	if err := nfsprivilege.Save(ctx, c, missing, nil); client.ErrorCode(err) != nfsprivilege.CodeNoShare {
		t.Errorf("a save for a missing shared folder answered %v, want code %d", err, nfsprivilege.CodeNoShare)
	}

	if err := share.Delete(ctx, c, name); err != nil {
		t.Errorf("delete shared folder: %v", err)
	}
}

func TestNFSPrivilegeContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.FileServ.NFS.SharePrivilege.")
}

func TestAccNFSPrivilegeContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

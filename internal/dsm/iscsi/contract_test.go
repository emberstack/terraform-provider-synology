package iscsi_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.ISCSI.LUN and SYNO.Core.ISCSI.Target answer the
// calls the provider makes, including the refusals it relies on, with a thin
// LUN on volume and targets of its own.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	lunName := dsmtest.Prefix + token + "-l"
	targetName, otherName := dsmtest.Prefix+token+"-t", dsmtest.Prefix+token+"-u"
	iqn := "iqn.2000-01.com.example:" + targetName

	uuid, err := iscsi.CreateLUN(ctx, c, lunName, "", volume, iscsi.GiB)
	if err != nil {
		t.Fatalf("create LUN: %v", err)
	}

	if _, err := iscsi.CreateLUN(ctx, c, lunName, "", volume, iscsi.GiB); client.ErrorCode(err) != iscsi.CodeLUNNameTaken {
		t.Errorf("create of a taken LUN name answered %v, want code %d", err, iscsi.CodeLUNNameTaken)
	}

	lun := func() iscsi.LUN {
		t.Helper()

		l, found, err := iscsi.FindLUN(ctx, c, lunName)
		if err != nil || !found {
			t.Fatalf("find LUN = %v, %v", found, err)
		}

		return l
	}

	if l := lun(); l.UUID != uuid || dsmtest.Str(l.Location) != volume || dsmtest.Str(l.Type) != iscsi.TypeThin || l.Size == nil ||
		*l.Size != iscsi.GiB || l.IsMapped() || dsmtest.Str(l.Description) != "" {
		t.Errorf("LUN after create = %+v", l)
	}

	if err := iscsi.SetLUN(ctx, c, uuid, "grown", 2*iscsi.GiB); err != nil {
		t.Fatalf("grow LUN: %v", err)
	}

	if l := lun(); l.Size == nil || *l.Size != 2*iscsi.GiB || dsmtest.Str(l.Description) != "grown" {
		t.Errorf("LUN after growing = size %v, description %q", l.Size, dsmtest.Str(l.Description))
	}

	if err := iscsi.SetLUN(ctx, c, uuid, "grown", iscsi.GiB); client.ErrorCode(err) != iscsi.CodeSizeRefused {
		t.Errorf("shrinking a LUN answered %v, want code %d", err, iscsi.CodeSizeRefused)
	}

	// A set without a size keeps it.
	if err := iscsi.SetLUN(ctx, c, uuid, "", 0); err != nil {
		t.Fatalf("set LUN description: %v", err)
	}

	if l := lun(); l.Size == nil || *l.Size != 2*iscsi.GiB || dsmtest.Str(l.Description) != "" {
		t.Errorf("LUN after a description change = size %v, description %q", l.Size, dsmtest.Str(l.Description))
	}

	id, err := iscsi.CreateTarget(ctx, c, targetName, iqn, iscsi.CHAP{AuthType: 1, User: "tfaccuser", Password: client.NewSecret("Tfacc-pass12")})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}

	for _, tc := range []struct {
		what, name, iqn string
		code            int
	}{
		{"a taken name", targetName, iqn + "x", iscsi.CodeTargetNameTaken},
		{"a taken IQN", otherName, iqn, iscsi.CodeIQNTaken},
		{"no IQN", otherName, "", iscsi.CodeTargetRefused},
	} {
		if _, err := iscsi.CreateTarget(ctx, c, tc.name, tc.iqn, iscsi.CHAP{}); client.ErrorCode(err) != tc.code {
			t.Errorf("create target with %s answered %v, want code %d", tc.what, err, tc.code)
		}
	}

	target := func() iscsi.Target {
		t.Helper()

		tg, found, err := iscsi.FindTarget(ctx, c, targetName)
		if err != nil || !found {
			t.Fatalf("find target = %v, %v", found, err)
		}

		return tg
	}

	tg := target()
	if tg.ID != id || dsmtest.Str(tg.IQN) != iqn || tg.AuthType == nil || *tg.AuthType != 1 || dsmtest.Str(tg.User) != "tfaccuser" || len(tg.LUNs) != 0 {
		t.Errorf("target after create = %+v", tg)
	}

	if err := iscsi.MapLUNs(ctx, c, tg, []string{uuid}); err != nil {
		t.Fatalf("map LUN: %v", err)
	}

	if tg := target(); !slices.Equal(tg.LUNs, []string{uuid}) {
		t.Errorf("target LUNs after map = %v", tg.LUNs)
	}

	if !lun().IsMapped() {
		t.Error("LUN not mapped after map_lun")
	}

	// A set without passwords keeps them; mutual CHAP adds its own.
	err = iscsi.SetTarget(ctx, c, tg, iqn+"-b", iscsi.CHAP{AuthType: 2, User: "tfaccuser2", MutualUser: "tfaccmutual", MutualPassword: client.NewSecret("Tfacc-mutual1")})
	if err != nil {
		t.Fatalf("set target: %v", err)
	}

	if tg := target(); dsmtest.Str(tg.IQN) != iqn+"-b" || tg.AuthType == nil || *tg.AuthType != 2 || dsmtest.Str(tg.User) != "tfaccuser2" ||
		dsmtest.Str(tg.MutualUser) != "tfaccmutual" {
		t.Errorf("target after set = %+v", tg)
	}

	if err := iscsi.SetTarget(ctx, c, tg, iqn, iscsi.CHAP{}); err != nil {
		t.Fatalf("set target without CHAP: %v", err)
	}

	if tg := target(); tg.AuthType == nil || *tg.AuthType != 0 {
		t.Errorf("target after turning CHAP off = %+v", tg)
	}

	if err := iscsi.UnmapLUNs(ctx, c, tg, []string{uuid}); err != nil {
		t.Fatalf("unmap LUN: %v", err)
	}

	if tg := target(); len(tg.LUNs) != 0 || lun().IsMapped() {
		t.Errorf("after unmap, target LUNs %v", tg.LUNs)
	}

	if err := iscsi.DeleteTarget(ctx, c, tg); err != nil {
		t.Fatalf("delete target: %v", err)
	}

	if _, found, err := iscsi.FindTarget(ctx, c, targetName); err != nil || found {
		t.Errorf("after delete, find target = %v, %v", found, err)
	}

	if err := iscsi.DeleteTarget(ctx, c, tg); client.ErrorCode(err) != iscsi.CodeTargetNotFound {
		t.Errorf("delete of a deleted target answered %v, want code %d", err, iscsi.CodeTargetNotFound)
	}

	if err := iscsi.DeleteLUN(ctx, c, uuid); err != nil {
		t.Fatalf("delete LUN: %v", err)
	}

	gone, err := kit.Converge(ctx, 2*time.Minute, func(ctx context.Context) (bool, error) {
		l, found, err := iscsi.FindLUN(ctx, c, lunName)
		if found && !l.Deleting() {
			t.Errorf("LUN after delete = %+v; want it deleting or gone", l)
		}

		return !found, err
	})
	if err != nil || !gone {
		t.Fatalf("the LUN is still listed: %v", err)
	}

	if err := iscsi.DeleteLUN(ctx, c, uuid); client.ErrorCode(err) != iscsi.CodeLUNNotFound {
		t.Errorf("delete of a deleted LUN answered %v, want code %d", err, iscsi.CodeLUNNotFound)
	}

	if err := iscsi.SetLUN(ctx, c, uuid, "", 0); client.ErrorCode(err) != iscsi.CodeLUNNotFound {
		t.Errorf("set of a deleted LUN answered %v, want code %d", err, iscsi.CodeLUNNotFound)
	}
}

func TestISCSIContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.ISCSI.")
}

func TestAccISCSIContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ISCSILUNs)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

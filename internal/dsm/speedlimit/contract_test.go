package speedlimit_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/speedlimit"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.BandwidthControl answers the calls the provider
// makes, including the refusals it relies on. Limits are on FTP only, which
// is off on the test DSM, so they slow no transfer.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	u, g, missing := dsmtest.Prefix+token+"-u", dsmtest.Prefix+token+"-g", dsmtest.Prefix+token+"-missing"

	if err := user.Create(ctx, c, u, user.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	if err := group.Create(ctx, c, g, ""); err != nil {
		t.Fatalf("create group: %v", err)
	}

	limits, err := speedlimit.Get(ctx, c, speedlimit.OwnerUser, u)
	if err != nil || len(limits) != len(speedlimit.Protocols) {
		t.Fatalf("limits of a new user = %+v, %v", limits, err)
	}

	for i, l := range limits {
		if l.Protocol != speedlimit.Protocols[i] || l.Policy != speedlimit.PolicyNone || l.Schedule != speedlimit.DefaultSchedule {
			t.Errorf("limit of a new user = %+v", l)
		}
	}

	ftp := speedlimit.Limit{Name: u, OwnerType: speedlimit.OwnerUser, Protocol: "FTP", Policy: speedlimit.PolicyEnabled, Upload: 100, Download: 200, Schedule: speedlimit.DefaultSchedule}
	if err := speedlimit.Set(ctx, c, ftp); err != nil {
		t.Errorf("set: %v", err)
	}

	if got, found, err := speedlimit.Find(ctx, c, speedlimit.OwnerUser, u, "FTP"); err != nil || !found || got != ftp {
		t.Errorf("after set, limit = %+v, %v, %v", got, found, err)
	}

	// Disabled keeps the limits; DSM never reports notexist again.
	ftp.Policy = speedlimit.PolicyDisabled
	if err := speedlimit.Set(ctx, c, ftp); err != nil {
		t.Errorf("set disabled: %v", err)
	}

	if got, _, err := speedlimit.Find(ctx, c, speedlimit.OwnerUser, u, "FTP"); err != nil || got != ftp {
		t.Errorf("after disabling, limit = %+v, %v", got, err)
	}

	scheduled := speedlimit.Limit{Name: g, OwnerType: speedlimit.OwnerGroup, Protocol: "FTP", Policy: speedlimit.PolicyScheduled,
		Upload: 10, Download: 20, CustomUpload: 30, CustomDownload: 40, Schedule: strings.Repeat("12", 84)}
	if err := speedlimit.Set(ctx, c, scheduled); err != nil {
		t.Errorf("set scheduled: %v", err)
	}

	if got, _, err := speedlimit.Find(ctx, c, speedlimit.OwnerGroup, g, "FTP"); err != nil || got != scheduled {
		t.Errorf("after a schedule, limit = %+v, %v", got, err)
	}

	// A row DSM does not store answers success with a false result.
	var refused *speedlimit.RowRefusedError

	err = speedlimit.Set(ctx, c, speedlimit.Limit{Name: missing, OwnerType: speedlimit.OwnerUser, Protocol: "FTP", Policy: speedlimit.PolicyEnabled, Schedule: speedlimit.DefaultSchedule})
	if !errors.As(err, &refused) {
		t.Errorf("a set for a missing user answered %v, want a refused row", err)
	}

	if _, err := speedlimit.Get(ctx, c, speedlimit.OwnerUser, missing); client.ErrorCode(err) != speedlimit.CodeNoSuchPrincipal {
		t.Errorf("get of a missing user answered %v, want code %d", err, speedlimit.CodeNoSuchPrincipal)
	}

	if err := user.Delete(ctx, c, u); err != nil {
		t.Errorf("delete user: %v", err)
	}

	if err := group.Delete(ctx, c, g); err != nil {
		t.Errorf("delete group: %v", err)
	}
}

// serviceContract changes FTP's switch and puts it back.
func serviceContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := speedlimit.ProtocolGet(ctx, c, "FTP")
	if err != nil {
		t.Fatalf("protocol get: %v", err)
	}

	want := speedlimit.Service{Policy: speedlimit.PolicyScheduled, Schedule: strings.Repeat("0", 168)}
	if err := speedlimit.ProtocolSet(ctx, c, "FTP", want); err != nil {
		t.Errorf("protocol set: %v", err)
	}

	if got, err := speedlimit.ProtocolGet(ctx, c, "FTP"); err != nil || got != want {
		t.Errorf("after protocol set, FTP = %+v, %v", got, err)
	}

	for _, bad := range []speedlimit.Service{{Policy: "tfacc", Schedule: want.Schedule}, {Policy: want.Policy, Schedule: "0"}} {
		if err := speedlimit.ProtocolSet(ctx, c, "FTP", bad); client.ErrorCode(err) != speedlimit.CodeBadService {
			t.Errorf("protocol set of %+v answered %v, want code %d", bad, err, speedlimit.CodeBadService)
		}
	}

	if err := speedlimit.ProtocolSet(ctx, c, "FTP", before); err != nil {
		t.Errorf("protocol restore: %v", err)
	}
}

func TestSpeedLimitContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")
	serviceContract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.BandwidthControl.")
}

func TestAccSpeedLimitContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users, acctest.Groups)

	contract(t, c, token)
}

// TestAccSpeedLimitServiceContract changes FTP's switch, a setting DSM keeps
// once, so it runs only with settings writes allowed, and restores it.
func TestAccSpeedLimitServiceContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (speedlimit.Service, error) { return speedlimit.ProtocolGet(ctx, c, "FTP") },
		func(ctx context.Context, s speedlimit.Service) error { return speedlimit.ProtocolSet(ctx, c, "FTP", s) })

	serviceContract(t, c)
}

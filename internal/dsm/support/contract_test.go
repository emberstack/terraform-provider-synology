package support_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/support"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the support switches answer. Enabling any of them opens
// the DSM to Synology or sends data off it, so the scenario only ever writes
// off, and only to a switch that is off already. Fast support is not written
// at all: DSM answers 10002 to a set of the value it has.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	a, err := support.GetAccess(ctx, c)
	if err != nil || a.RemoteSupport == nil || a.FastSupport == nil || a.DeviceAnalytics == nil {
		t.Fatalf("get = %+v, %v", a, err)
	}

	if *a.RemoteSupport || *a.DeviceAnalytics {
		t.Fatalf("remote support or device analytics is on; the contract runs only on a DSM with both off")
	}

	if err := support.SetRemoteSupport(ctx, c, false); err != nil {
		t.Errorf("set remote support off: %v", err)
	}

	if err := support.SetDeviceAnalytics(ctx, c, false); err != nil {
		t.Errorf("set device analytics off: %v", err)
	}

	if got, err := support.GetAccess(ctx, c); err != nil || dsmtest.True(got.RemoteSupport) || dsmtest.True(got.DeviceAnalytics) {
		t.Errorf("after the sets = %+v, %v", got, err)
	}
}

func TestSupportContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.SupportService.", "SYNO.Core.SupportForm.", "SYNO.Core.DataCollect.")
}

func TestAccSupportContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	contract(t, c)
}

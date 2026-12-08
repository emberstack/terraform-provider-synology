package upgrade_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/upgrade"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the update settings answer: every set sends back what DSM
// already has, alone or together, and an out-of-range schedule is refused
// with nothing changed, so the DSM is left as it was.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	s, err := upgrade.GetSettings(ctx, c)
	if err != nil || s.AutoUpdate == nil || s.Schedule == nil {
		t.Fatalf("get update settings = %+v, %v", s, err)
	}

	kept := func(what string) {
		t.Helper()

		if got, err := upgrade.GetSettings(ctx, c); err != nil || !reflect.DeepEqual(got, s) {
			t.Errorf("after %s the update settings read %+v, %v; want %+v", what, got, err, s)
		}
	}

	if err := upgrade.Set(ctx, c, s.AutoUpdate, s.Schedule); err != nil {
		t.Errorf("set policy and schedule: %v", err)
	}

	kept("a set of both")

	if err := upgrade.Set(ctx, c, s.AutoUpdate, nil); err != nil {
		t.Errorf("set policy alone: %v", err)
	}

	kept("a set of the policy alone")

	if err := upgrade.Set(ctx, c, nil, s.Schedule); err != nil {
		t.Errorf("set schedule alone: %v", err)
	}

	kept("a set of the schedule alone")

	bad := *s.Schedule
	bad.Hour = 24

	if err := upgrade.Set(ctx, c, nil, &bad); client.ErrorCode(err) != upgrade.CodeRefused {
		t.Errorf("set with hour 24 = %v, want code %d", err, upgrade.CodeRefused)
	}

	kept("a refused set")
}

func TestUpgradeContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Upgrade.Setting.")
}

func TestAccUpgradeContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	contract(t, c)
}

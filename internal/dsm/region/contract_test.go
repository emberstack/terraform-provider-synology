package region_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the regional options answer: every set sends the values DSM
// already has, so the DSM is left as it was. The clock is never sent.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	tm, err := region.GetTime(ctx, c)
	if err != nil || tm.Mode == nil || tm.Timezone == nil || tm.DateFormat == nil || tm.TimeFormat == nil {
		t.Fatalf("get time = %+v, %v; want every field", tm, err)
	}

	zones, err := region.ListZones(ctx, c)
	if err != nil || !slices.ContainsFunc(zones, func(z region.Zone) bool { return z.Name == *tm.Timezone && z.Display != "" }) {
		t.Errorf("listzone = %d zones, %v; want DSM's own zone among them", len(zones), err)
	}

	if *tm.Mode == region.ModeNTP {
		if err := region.SetTime(ctx, c, tm); err != nil {
			t.Errorf("set time: %v", err)
		}

		zone := "tfacc-nowhere"
		nowhere := tm
		nowhere.Timezone = &zone

		if err := region.SetTime(ctx, c, nowhere); client.ErrorCode(err) != region.CodeNoSuchZone {
			t.Errorf("set time with an unknown zone answered %v, want code %d", err, region.CodeNoSuchZone)
		}
	} else {
		t.Logf("DSM keeps time manually; NTP set skipped")
	}

	f, err := region.GetFormat(ctx, c)
	if err != nil || !reflect.DeepEqual(f, region.Format{Date: tm.DateFormat, Time: tm.TimeFormat}) {
		t.Errorf("get format = %s, %s, %v; want the formats NTP get answers", dsmtest.Str(f.Date), dsmtest.Str(f.Time), err)
	}

	if err := region.SetFormat(ctx, c, f); err != nil {
		t.Errorf("set format: %v", err)
	}

	l, err := region.GetLanguage(ctx, c)
	if err != nil {
		t.Fatalf("get language: %v", err)
	}

	if err := region.SetLanguage(ctx, c, l); err != nil {
		t.Errorf("set language: %v", err)
	}

	server, err := region.GetTimeServer(ctx, c)
	if err != nil || server == nil {
		t.Fatalf("get time server = %v, %v", server, err)
	}

	if err := region.SetTimeServer(ctx, c, *server); err != nil {
		t.Errorf("set time server: %v", err)
	}

	if got, err := region.GetTime(ctx, c); err != nil || !reflect.DeepEqual(got, tm) {
		t.Errorf("after the sets time reads zone %s, server %s, formats %s and %s, %v; want what it read before",
			dsmtest.Str(got.Timezone), dsmtest.Str(got.Server), dsmtest.Str(got.DateFormat), dsmtest.Str(got.TimeFormat), err)
	}
}

func TestRegionContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Region.")
}

func TestAccRegionContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	contract(t, c)
}

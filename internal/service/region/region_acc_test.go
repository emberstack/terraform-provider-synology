package region_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmregion "github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

type zoneServer struct{ zone, server string }

// TestAccTime moves DSM to another time zone and NTP server, and back. It
// never sets the clock. It shifts every schedule for its length, so it must
// not run beside tests of scheduled tasks.
func TestAccTime(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (zoneServer, error) {
		tm, err := dsmregion.GetTime(ctx, c)
		if err != nil {
			return zoneServer{}, fmt.Errorf("reading time: %w", err)
		}

		if tm.Mode != nil && *tm.Mode != dsmregion.ModeNTP {
			return zoneServer{}, fmt.Errorf("DSM keeps time manually; the test runs only on a DSM in NTP mode")
		}

		if err := tm.Check(); err != nil {
			return zoneServer{}, fmt.Errorf("reading time: %w", err)
		}

		return zoneServer{*tm.Timezone, *tm.Server}, nil
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, z zoneServer) error { return restoreTime(ctx, c, z) })

	before, err := read(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	zone := "Helsinki"
	if before.zone == zone {
		zone = "Athens"
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_time\" \"test\" {\n  timezone   = %q\n  ntp_server = \"pool.ntp.org\"\n}\n", zone)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_time.test", "timezone", zone),
					resource.TestCheckResourceAttr("synology_time.test", "ntp_server", "pool.ntp.org"),
				),
			},
			{ResourceName: "synology_time.test", ImportState: true, ImportStateId: "time", ImportStateVerify: true},
			{ResourceName: "synology_time.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				Config:      acctest.LiveConfig("resource \"synology_time\" \"test\" {\n  timezone = \"Nowhere\"\n}\n"),
				ExpectError: regexp.MustCompile(`DSM has no time zone "Nowhere"`),
			},
		},
	})
}

func restoreTime(ctx context.Context, c *client.Client, z zoneServer) error {
	defer dsm.Serialize(c, dsmregion.Lock)()

	tm, err := dsmregion.GetTime(ctx, c)
	if err != nil {
		return err
	}

	tm.Timezone, tm.Server = &z.zone, &z.server

	return dsmregion.SetTime(ctx, c, tm)
}

// TestAccRegion changes the date format and puts it back.
func TestAccRegion(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (string, error) {
		f, err := dsmregion.GetFormat(ctx, c)
		if err != nil {
			return "", fmt.Errorf("reading formats: %w", err)
		}

		if err := f.Check(); err != nil {
			return "", fmt.Errorf("reading formats: %w", err)
		}

		return *f.Date, nil
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, date string) error {
		now, err := dsmregion.GetFormat(ctx, c)
		if err != nil {
			return err
		}

		now.Date = &date

		return dsmregion.SetFormat(ctx, c, now)
	})

	before, err := read(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	format := "Y/m/d"
	if before == format {
		format = "Y-m-d"
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_region\" \"test\" {\n  date_format = %q\n}\n", format)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_region.test", "date_format", format),
					resource.TestCheckResourceAttrSet("synology_region.test", "language"),
				),
			},
			{ResourceName: "synology_region.test", ImportState: true, ImportStateId: "region", ImportStateVerify: true},
			{ResourceName: "synology_region.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

// TestAccTimeServer turns DSM's NTP service on and off.
func TestAccTimeServer(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	read := func(ctx context.Context) (bool, error) {
		on, err := dsmregion.GetTimeServer(ctx, c)
		if err != nil || on == nil {
			return false, fmt.Errorf("reading the NTP service: %w", err)
		}

		return *on, nil
	}

	acctest.SettingsSnapshot(t, read, func(ctx context.Context, on bool) error { return dsmregion.SetTimeServer(ctx, c, on) })

	before, err := read(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	config := func(on bool) string {
		return acctest.LiveConfig(fmt.Sprintf("resource \"synology_time_server\" \"test\" {\n  enabled = %t\n}\n", on))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: config(!before), Check: resource.TestCheckResourceAttr("synology_time_server.test", "enabled", fmt.Sprint(!before))},
			{ResourceName: "synology_time_server.test", ImportState: true, ImportStateId: "time_server", ImportStateVerify: true},
			{Config: config(before), Check: resource.TestCheckResourceAttr("synology_time_server.test", "enabled", fmt.Sprint(before))},
		},
	})
}

// TestAccTimeZonesDataSource reads the time zones; it changes nothing.
func TestAccTimeZonesDataSource(t *testing.T) {
	acctest.PreCheck(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`data "synology_time_zones" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_time_zones.all", "zones.0.name"),
				resource.TestCheckResourceAttrSet("data.synology_time_zones.all", "zones.0.display"),
				resource.TestCheckTypeSetElemNestedAttrs("data.synology_time_zones.all", "zones.*", map[string]string{"name": "Athens", "offset_seconds": "7200"}),
			),
		}},
	})
}

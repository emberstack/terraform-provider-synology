package region_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	ntpAPI      = "SYNO.Core.Region.NTP"
	languageAPI = "SYNO.Core.Region.Language"
	formatAPI   = "SYNO.Core.Region.NTP.DateTimeFormat"
	serverAPI   = "SYNO.Core.Region.NTP.Server"
)

func holds(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(api)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

func sent(f *dsmfake.Fake, apiMethod string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.LastKeys(apiMethod); !slices.Equal(got, want) {
			return fmt.Errorf("the last %s sent %v, want %v", apiMethod, got, want)
		}

		return nil
	}
}

func TestTime(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             holds(f, ntpAPI, "timezone", "Helsinki"),
		Steps: []resource.TestStep{
			{
				// The whole form travels, with DSM's formats; never the clock.
				PreConfig: func() { f.ChangeSetting(ntpAPI, "date_format", "Y-m-d") },
				Config:    acctest.FakeConfig(f, `resource "synology_time" "test" { timezone = "Helsinki" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_time.test", "id", "time"),
					resource.TestCheckResourceAttr("synology_time.test", "ntp_server", "time.google.com"),
					holds(f, ntpAPI, "timezone", "Helsinki"),
					holds(f, ntpAPI, "date_format", "Y-m-d"),
					sent(f, ntpAPI+".set", "date_format", "enable_ntp", "server", "time_format", "timezone"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_time" "test" {
  timezone   = "Helsinki"
  ntp_server = "pool.ntp.org"
}
`),
				Check: holds(f, ntpAPI, "server", "pool.ntp.org"),
			},
			{ResourceName: "synology_time.test", ImportState: true, ImportStateId: "time", ImportStateVerify: true},
			{ResourceName: "synology_time.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				Config:      acctest.FakeConfig(f, `resource "synology_time" "test" { timezone = "Nowhere" }`),
				ExpectError: regexp.MustCompile(`DSM has no time zone "Nowhere"`),
			},
		},
	})

	if n := f.Calls(ntpAPI + ".sync"); n != 0 {
		t.Errorf("%d sync calls; the provider never sets the clock", n)
	}
}

func TestTimeManualMode(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(ntpAPI, "enable_ntp", "manual")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				// The time zone alone would switch DSM to NTP unasked.
				Config:      acctest.FakeConfig(f, `resource "synology_time" "test" { timezone = "Helsinki" }`),
				ExpectError: regexp.MustCompile(`DSM keeps time manually`),
			},
			{
				// A server switches it to NTP on purpose.
				Config: acctest.FakeConfig(f, `
resource "synology_time" "test" {
  timezone   = "Helsinki"
  ntp_server = "pool.ntp.org"
}
`),
				Check: holds(f, ntpAPI, "enable_ntp", "ntp"),
			},
		},
	})
}

func TestTimeValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `resource "synology_time" "test" { ntp_server = "a.example.com,b.example.com" }`),
			ExpectError: regexp.MustCompile(`DSM keeps one server`),
		}},
	})
}

func TestRegion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "synology_region" "test" {
  notification_language = "fre"
  date_format           = "Y/m/d"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_region.test", "language", "def"),
					holds(f, languageAPI, "maillang", "fre"),
					holds(f, ntpAPI, "date_format", "Y/m/d"),
					sent(f, languageAPI+".set", "codepage", "language", "maillang"),
					sent(f, formatAPI+".set", "date_format", "time_format"),
				),
			},
			{ResourceName: "synology_region.test", ImportState: true, ImportStateId: "region", ImportStateVerify: true},
			{ResourceName: "synology_region.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

func TestRegionValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `resource "synology_region" "test" { codepage = "" }`),
			ExpectError: regexp.MustCompile(`codepage must not be empty`),
		}},
	})
}

func TestTimeServer(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `resource "synology_time_server" "test" { enabled = true }`),
				Check:  holds(f, serverAPI, "enable", true),
			},
			{ResourceName: "synology_time_server.test", ImportState: true, ImportStateId: "time_server", ImportStateVerify: true},
			{ResourceName: "synology_time_server.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

func TestTimeZonesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_time_zones" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_time_zones.all", "zones.#", "4"),
				resource.TestCheckResourceAttr("data.synology_time_zones.all", "zones.0.name", "Pacific"),
				resource.TestCheckResourceAttr("data.synology_time_zones.all", "zones.0.offset_seconds", "-28800"),
				resource.TestCheckResourceAttr("data.synology_time_zones.all", "zones.2.name", "Athens"),
			),
		}},
	})
}

// DSM keeps time by hand and still stores its last NTP server. Configuring
// that server switches DSM to NTP: while DSM keeps time by hand, ntp_server
// reads as null, so the configured server is a change.
func TestTimeManualModeSwitchedToStoredServer(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(ntpAPI, "enable_ntp", "manual")

	config := acctest.FakeConfig(f, `
resource "synology_time" "test" {
  ntp_server = "time.google.com"
}
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  holds(f, ntpAPI, "enable_ntp", "ntp"),
			},
			{
				// Switched to manual in DSM later: the next plan shows it.
				PreConfig: func() { f.ChangeSetting(ntpAPI, "enable_ntp", "manual") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_time.test", plancheck.ResourceActionUpdate)},
				},
				Check: holds(f, ntpAPI, "enable_ntp", "ntp"),
			},
		},
	})
}

// A manual-mode DSM whose zone already matches: nothing needs writing, but
// the resource keeps DSM on NTP, so the check's refusal is an error, not
// "the change took effect".
func TestTimeManualModeMatchingZoneRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(ntpAPI, "enable_ntp", "manual")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, `resource "synology_time" "test" { timezone = "Athens" }`),
			ExpectError: regexp.MustCompile(`DSM keeps time manually`),
		}},
	})

	if n := f.Calls(ntpAPI + ".set"); n != 0 {
		t.Errorf("%d set calls; a refused configuration writes nothing", n)
	}
}

package region_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	ntpAPI      = "SYNO.Core.Region.NTP"
	languageAPI = "SYNO.Core.Region.Language"
	formatAPI   = "SYNO.Core.Region.NTP.DateTimeFormat"
	serverAPI   = "SYNO.Core.Region.NTP.Server"
)

func TestTime(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             acctest.FakeHolds(f, ntpAPI, "timezone", "Helsinki"),
		Steps: []resource.TestStep{
			{
				// The whole form travels, with DSM's formats; never the clock.
				PreConfig: func() { f.ChangeSetting(ntpAPI, "date_format", "Y-m-d") },
				Config:    acctest.FakeConfig(f, `resource "synology_time" "test" { timezone = "Helsinki" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_time.test", "id", "time"),
					resource.TestCheckResourceAttr("synology_time.test", "ntp_server", "time.google.com"),
					acctest.FakeHolds(f, ntpAPI, "timezone", "Helsinki"),
					acctest.FakeHolds(f, ntpAPI, "date_format", "Y-m-d"),
					acctest.FakeSent(f, ntpAPI+".set", "date_format", "enable_ntp", "server", "time_format", "timezone"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_time" "test" {
  timezone   = "Helsinki"
  ntp_server = "pool.ntp.org"
}
`),
				Check: acctest.FakeHolds(f, ntpAPI, "server", "pool.ntp.org"),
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
				Check: acctest.FakeHolds(f, ntpAPI, "enable_ntp", "ntp"),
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
					acctest.FakeHolds(f, languageAPI, "maillang", "fre"),
					acctest.FakeHolds(f, ntpAPI, "date_format", "Y/m/d"),
					acctest.FakeSent(f, languageAPI+".set", "codepage", "language", "maillang"),
					acctest.FakeSent(f, formatAPI+".set", "date_format", "time_format"),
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
				Check:  acctest.FakeHolds(f, serverAPI, "enable", true),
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
				Check:  acctest.FakeHolds(f, ntpAPI, "enable_ntp", "ntp"),
			},
			{
				// Switched to manual in DSM later: the next plan shows it.
				PreConfig: func() { f.ChangeSetting(ntpAPI, "enable_ntp", "manual") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_time.test", plancheck.ResourceActionUpdate)},
				},
				Check: acctest.FakeHolds(f, ntpAPI, "enable_ntp", "ntp"),
			},
		},
	})
}

// A manual-mode DSM whose zone already matches needs no write, so nothing
// would switch it to NTP and the resource applies.
func TestTimeManualModeMatchingZone(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ChangeSetting(ntpAPI, "enable_ntp", "manual")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `resource "synology_time" "test" { timezone = "Athens" }`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("synology_time.test", "ntp_server"),
				acctest.FakeCalls(f, ntpAPI+".set", 0),
				acctest.FakeHolds(f, ntpAPI, "enable_ntp", "manual"),
			),
		}},
	})
}

// A reply without part of the time form reads, and a configuration it still
// shows plans nothing. A change is refused before anything is sent, because
// the form travels whole, until DSM answers the field again.
func TestTimeIncompleteReply(t *testing.T) {
	t.Parallel()

	for key, had := range map[string]string{
		"enable_ntp": "ntp", "server": "time.google.com", "date_format": "m/d/Y", "time_format": "H:i",
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			zone := func(name string) string {
				return acctest.FakeConfig(f, `resource "synology_time" "test" { timezone = "`+name+`" }`)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: zone("Helsinki"), Check: acctest.FakeCalls(f, ntpAPI+".set", 1)},
					{
						PreConfig: func() { f.ChangeSetting(ntpAPI, key, nil) },
						Config:    zone("Helsinki"),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
						},
					},
					{
						Config:      zone("Athens"),
						ExpectError: regexp.MustCompile(`its\s+reply\s+lacks\s+` + key + `;\s+nothing\s+was\s+sent`),
					},
					{
						// The refused write left the fake as it was.
						PreConfig: func() {
							if n := f.Calls(ntpAPI + ".set"); n != 1 {
								t.Errorf("%d set calls, want the first step's only", n)
							}

							f.ChangeSetting(ntpAPI, key, had)
						},
						Config: zone("Athens"),
						Check: resource.ComposeAggregateTestCheckFunc(
							acctest.FakeHolds(f, ntpAPI, "timezone", "Athens"),
							acctest.FakeHolds(f, ntpAPI, key, had),
							acctest.FakeCalls(f, ntpAPI+".set", 2),
						),
					},
				},
			})
		})
	}
}

// The languages and the formats travel each as a whole group. A setting DSM's
// reply lacks reads as null and stops only a write of its own group, but a
// change of both groups sends neither.
func TestRegionIncompleteReply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(language, dateFormat string) string {
		return acctest.FakeConfig(f, `
resource "synology_region" "test" {
  notification_language = "`+language+`"
  date_format           = "`+dateFormat+`"
}
`)
	}
	calls := func(languages, formats int) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			acctest.FakeCalls(f, languageAPI+".set", languages),
			acctest.FakeCalls(f, formatAPI+".set", formats),
		)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("fre", "Y/m/d"), Check: calls(1, 1)},
			{
				PreConfig:   func() { f.ChangeSetting(languageAPI, "codepage", nil) },
				Config:      config("ger", "Y/m/d"),
				ExpectError: regexp.MustCompile(`its\s+reply\s+lacks\s+codepage`),
			},
			{
				// The formats are whole.
				Config: config("fre", "Y-m-d"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("synology_region.test", "codepage"),
					calls(1, 2),
				),
			},
			{
				PreConfig: func() {
					f.ChangeSetting(languageAPI, "codepage", "enu")
					f.ChangeSetting(ntpAPI, "time_format", nil)
				},
				Config:      config("ger", "m/d/Y"),
				ExpectError: regexp.MustCompile(`its\s+reply\s+lacks\s+time_format`),
			},
			{
				// The languages, sent first, were whole and not sent either.
				Config: config("fre", "Y-m-d"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("synology_region.test", "time_format"),
					calls(1, 2),
				),
			},
		},
	})
}

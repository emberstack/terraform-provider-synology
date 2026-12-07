package systeminfo_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const config = `data "synology_system_info" "nas" {}`

func TestSystemInfoDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	const ds = "data.synology_system_info.nas"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, config),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "model", "DS923+"),
					resource.TestCheckResourceAttr(ds, "version", "DSM 7.4.1-90080 Update 2"),
					resource.TestCheckResourceAttr(ds, "product_version", "7.4.1"),
					resource.TestCheckResourceAttr(ds, "build_number", "90080"),
					resource.TestCheckResourceAttr(ds, "update_number", "2"),
					resource.TestCheckResourceAttr(ds, "serial", "0000FAKE0000"),
					resource.TestCheckResourceAttr(ds, "time_zone", "Amsterdam"),
					resource.TestCheckResourceAttr(ds, "tested", "true"),
					resource.TestCheckNoResourceAttr(ds, "uptime"),
				),
			},
			{
				// Another release: read as it is, and not tested.
				PreConfig: func() { f.SetSystemInfo("firmware_ver", "DSM 7.4.1-90080") },
				Config:    acctest.FakeConfig(f, config),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "version", "DSM 7.4.1-90080"),
					resource.TestCheckResourceAttr(ds, "build_number", "90080"),
					resource.TestCheckResourceAttr(ds, "update_number", "0"),
					resource.TestCheckResourceAttr(ds, "tested", "false"),
				),
			},
			{
				// A version of another form: kept as DSM reports it, with
				// nothing read from it, and not tested.
				PreConfig: func() { f.SetSystemInfo("firmware_ver", "DSM 8.0 Beta") },
				Config:    acctest.FakeConfig(f, config),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "version", "DSM 8.0 Beta"),
					resource.TestCheckNoResourceAttr(ds, "product_version"),
					resource.TestCheckNoResourceAttr(ds, "build_number"),
					resource.TestCheckNoResourceAttr(ds, "update_number"),
					resource.TestCheckResourceAttr(ds, "tested", "false"),
				),
			},
			{
				// A field DSM leaves out is null.
				PreConfig: func() {
					f.SetSystemInfo("firmware_ver", nil)
					f.SetSystemInfo("serial", nil)
				},
				Config: acctest.FakeConfig(f, config),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(ds, "version"),
					resource.TestCheckNoResourceAttr(ds, "serial"),
					resource.TestCheckResourceAttr(ds, "model", "DS923+"),
					resource.TestCheckResourceAttr(ds, "tested", "false"),
				),
			},
		},
	})
}

// TestSystemInfoNotAdministrator: DSM answers 105 to an account outside the
// administrators group, and the error says what to change.
func TestSystemInfoNotAdministrator(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.FailOnce("SYNO.Core.System.info", 105) },
			Config:      acctest.FakeConfig(f, config),
			ExpectError: regexp.MustCompile(`Reading DSM system information[\s\S]*DSM\s+error\s+105[\s\S]*administrators\s+group`),
		}},
	})
}

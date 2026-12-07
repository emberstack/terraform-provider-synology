package systeminfo_test

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccSystemInfo reads the test DSM and changes nothing. The test DSM runs
// the tested release; the serial is checked to be set, never printed.
func TestAccSystemInfo(t *testing.T) {
	acctest.PreCheck(t)

	// The provider runs in this process, so the plugin's own sign-out at exit
	// never runs; sign out every session the Terraform commands opened.
	t.Cleanup(func() { client.CloseAll(5 * time.Second) })

	const ds = "data.synology_system_info.nas"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(config),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet(ds, "model"),
				resource.TestCheckResourceAttrSet(ds, "serial"),
				resource.TestCheckResourceAttrSet(ds, "time_zone"),
				resource.TestCheckResourceAttr(ds, "version", "DSM 7.4.1-90080 Update 2"),
				resource.TestCheckResourceAttr(ds, "product_version", "7.4.1"),
				resource.TestCheckResourceAttr(ds, "build_number", "90080"),
				resource.TestCheckResourceAttr(ds, "update_number", "2"),
				resource.TestCheckResourceAttr(ds, "tested", "true"),
			),
		}},
	})
}

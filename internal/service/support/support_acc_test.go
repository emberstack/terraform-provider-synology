package support_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	dsmsupport "github.com/emberstack/terraform-provider-synology/internal/dsm/support"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccSupportAccess applies the hardening baseline, everything off, and
// imports it. Turning a switch on opens the DSM to Synology or sends data off
// it, so this test never does; the offline tests cover it.
func TestAccSupportAccess(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	a, err := dsmsupport.GetAccess(context.Background(), c)
	if err != nil {
		t.Fatalf("reading support access: %v", err)
	}

	if a.RemoteSupport == nil || a.FastSupport == nil || a.DeviceAnalytics == nil || *a.RemoteSupport || *a.FastSupport || *a.DeviceAnalytics {
		t.Skip("a support switch is on or unknown on this DSM; the test applies the all-off baseline only to a DSM that has it")
	}

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmsupport.Access, error) { return dsmsupport.GetAccess(ctx, c) },
		func(context.Context, dsmsupport.Access) error {
			return fmt.Errorf("the test turned a support switch on; turn it off in DSM")
		})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig("resource \"synology_support_access\" \"test\" {\n  remote_support_enabled = false\n  fast_support           = false\n  device_analytics       = false\n}\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_support_access.test", "remote_support_enabled", "false"),
					resource.TestCheckResourceAttr("synology_support_access.test", "fast_support", "false"),
					resource.TestCheckResourceAttr("synology_support_access.test", "device_analytics", "false"),
				),
			},
			{ResourceName: "synology_support_access.test", ImportState: true, ImportStateId: "support_access", ImportStateVerify: true},
			{ResourceName: "synology_support_access.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})
}

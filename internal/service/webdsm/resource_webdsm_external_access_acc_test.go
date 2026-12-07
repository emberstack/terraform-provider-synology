package webdsm_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	dsmwebdsm "github.com/emberstack/terraform-provider-synology/internal/dsm/webdsm"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// The external address changes only the links DSM generates; the snapshot
// puts the one the test found back.
func TestAccWebDSMExternalAccess(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t)

	// The guarded client writes only prefixed hostnames, so it could not put
	// a real one back.
	if before, err := dsmwebdsm.GetExternal(context.Background(), c); err != nil {
		t.Fatalf("reading the external access address: %v", err)
	} else if before.Hostname != "" && !strings.HasPrefix(before.Hostname, "tfacc-") {
		t.Skip("DSM's external access hostname is set and lacks the write prefix, so the write guard would refuse to put it back after the test")
	}

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmwebdsm.External, error) { return dsmwebdsm.GetExternal(ctx, c) },
		func(ctx context.Context, e dsmwebdsm.External) error { return dsmwebdsm.SetExternal(ctx, c, e) })

	host := "tfacc-" + token + ".example.com"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_webdsm_external_access\" \"test\" {\n  hostname = %q\n  http_port = 15000\n  https_port = 15001\n}\n", host)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "hostname", host),
					resource.TestCheckResourceAttr(addr, "http_port", "15000"),
					resource.TestCheckResourceAttr(addr, "https_port", "15001"),
				),
			},
			{ResourceName: addr, ImportState: true, ImportStateId: "dsm_external_access", ImportStateVerify: true},
			{ResourceName: addr, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				Config: acctest.LiveConfig(fmt.Sprintf("resource \"synology_webdsm_external_access\" \"test\" {\n  hostname = %q\n  http_port = 0\n  https_port = 0\n}\n", host)),
				Check:  resource.TestCheckResourceAttr(addr, "https_port", "0"),
			},
		},
	})
}

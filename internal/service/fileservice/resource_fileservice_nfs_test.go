package fileservice_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A DSM that does not say which NFS version it supports still takes writes:
// the version is compared only when both sides are known.
func TestFileServiceNFSUnknownSupport(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFileServiceSetting(apiNFS, "support_major_ver", nil)
	f.SetFileServiceSetting(apiNFS, "support_minor_ver", nil)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "synology_fileservice_nfs", "  enabled = true\n  max_protocol = \"nfs4\"\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				holds(f, apiNFS, "enable_nfs", true),
				holds(f, apiNFS, "enable_nfs_v4", true),
				resource.TestCheckNoResourceAttr("synology_fileservice_nfs.test", "max_supported_protocol"),
			),
		}},
	})
}

package fileservice_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// DSM shows 0 for a custom port it does not have, and takes 0 back while the
// custom ports are off, so a configuration copied from state applies.
func TestFileServiceNFSAdvancedNoPorts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "synology_fileservice_nfs_advanced", "  custom_ports_enabled = false\n  statd_port = 0\n  nlm_port = 0\n  read_size = 16384\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				holds(f, apiNFS, "read_size", 16384),
				holds(f, apiNFSAdvanced, "custom_port_enable", 0),
				holds(f, apiNFSAdvanced, "statd_port", 0),
				holds(f, apiNFSAdvanced, "nlm_port", 0),
			),
		}},
	})
}

// custom_ports_enabled = true known at plan accepts a port known only at
// apply: the rule asks whether each port is set, not whether it is known.
func TestFileServiceNFSAdvancedUnknownPortAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	// The late port changes in every step, so terraform_data plans its
	// output unknown each time.
	nfs := func(late int, statd, nlm string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "late" {
  input = %d
}

resource "synology_fileservice_nfs_advanced" "test" {
  custom_ports_enabled = true
  statd_port           = %s
  nlm_port             = %s
}
`, late, statd, nlm))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: nfs(40002, "40001", "terraform_data.late.output"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiNFSAdvanced, "custom_port_enable", 1),
					holds(f, apiNFSAdvanced, "statd_port", 40001),
					holds(f, apiNFSAdvanced, "nlm_port", 40002),
				),
			},
			{
				Config: nfs(40003, "terraform_data.late.output", "40004"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiNFSAdvanced, "statd_port", 40003),
					holds(f, apiNFSAdvanced, "nlm_port", 40004),
				),
			},
		},
	})
}

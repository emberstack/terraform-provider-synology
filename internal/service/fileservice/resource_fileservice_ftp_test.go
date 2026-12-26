package fileservice_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Cross-field rules wait for values known only at apply: a passive range
// whose upper end comes from another resource plans and applies.
func TestFileServiceFTPPassiveRangeUnknownAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "terraform_data" "hi" {
  input = 56010
}

resource "synology_fileservice_ftp" "test" {
  custom_passive_ports = true
  passive_port_min     = 56000
  passive_port_max     = terraform_data.hi.output
}
`),
				Check: holds(f, apiFTP, "custom_port", "56000:56010"),
			},
		},
	})

	// A range left half-configured is still refused.
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, "synology_fileservice_ftp", "  passive_port_min = 56000\n"),
			ExpectError: regexp.MustCompile(`Incomplete passive range`),
		}},
	})
}

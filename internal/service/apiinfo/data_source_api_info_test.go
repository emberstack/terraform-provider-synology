package apiinfo_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// TestAPIInfoDataSource needs no credentials: Configure makes no network call
// and synology_api_info never signs in.
func TestAPIInfoDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(nil),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
data "synology_api_info" "auth" {
  names = ["SYNO.API.Auth", "SYNO.Not.Offered"]
}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_api_info.auth", "apis.%", "1"),
				resource.TestCheckResourceAttr("data.synology_api_info.auth", "apis.SYNO.API.Auth.path", "entry.cgi"),
				resource.TestCheckResourceAttr("data.synology_api_info.auth", "apis.SYNO.API.Auth.max_version", "7"),
			),
		}},
	})

	if f.Logins() != 0 {
		t.Fatalf("synology_api_info signed in %d times", f.Logins())
	}
}

// Without names every API is listed; an empty list, such as a filtered
// variable, asks for none.
func TestAPIInfoDataSourceNames(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(nil),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, "data \"synology_api_info\" \"all\" {}\n"),
				Check:  resource.TestCheckResourceAttr("data.synology_api_info.all", "apis.SYNO.API.Auth.path", "entry.cgi"),
			},
			{
				Config: acctest.FakeConfig(f, "data \"synology_api_info\" \"none\" {\n  names = []\n}\n"),
				Check:  resource.TestCheckResourceAttr("data.synology_api_info.none", "apis.%", "0"),
			},
		},
	})
}

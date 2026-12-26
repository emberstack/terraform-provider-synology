package notification_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestNotificationVariables(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `resource "synology_notification_variables" "test" { url = "https://nas.example.com:5001" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, variablesAPI, "http_url", "https://nas.example.com:5001"),
					resource.TestCheckResourceAttr("synology_notification_variables.test", "company_name", "Synology"),
				),
			},
			{ResourceName: "synology_notification_variables.test", ImportState: true, ImportStateId: "notification_variables", ImportStateVerify: true},
		},
	})
}

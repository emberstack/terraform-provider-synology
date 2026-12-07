package configbackup_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccConfigBackupDataSource reads the backup's state; it changes nothing.
func TestAccConfigBackupDataSource(t *testing.T) {
	acctest.PreCheck(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(`data "synology_config_backup" "this" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("data.synology_config_backup.this", "enabled"),
				resource.TestCheckResourceAttrSet("data.synology_config_backup.this", "last_status"),
				resource.TestCheckResourceAttrSet("data.synology_config_backup.this", "encryption_method"),
			),
		}},
	})
}

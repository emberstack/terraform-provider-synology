package configbackup_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestConfigBackupDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				// Off, as on a DSM without a Synology account: no times.
				Config: acctest.FakeConfig(f, `data "synology_config_backup" "this" {}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_config_backup.this", "enabled", "false"),
					resource.TestCheckResourceAttr("data.synology_config_backup.this", "encryption_method", "manual"),
					resource.TestCheckResourceAttr("data.synology_config_backup.this", "last_status", "none"),
					resource.TestCheckNoResourceAttr("data.synology_config_backup.this", "last_success_time"),
					resource.TestCheckNoResourceAttr("data.synology_config_backup.this", "fail_reason_code"),
				),
			},
			{
				PreConfig: func() {
					f.SetConfigBackup(map[string]any{
						"enable": true, "enc_method": "auto", "last_status": "fail",
						"last_check_time": 1767268800, "last_success_time": 0, "fail_reason_code": 4458,
					})
				},
				Config: acctest.FakeConfig(f, `data "synology_config_backup" "this" {}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.synology_config_backup.this", "enabled", "true"),
					resource.TestCheckResourceAttr("data.synology_config_backup.this", "last_check_time", "2026-01-01T12:00:00Z"),
					resource.TestCheckNoResourceAttr("data.synology_config_backup.this", "last_success_time"),
					resource.TestCheckResourceAttr("data.synology_config_backup.this", "fail_reason_code", "4458"),
				),
			},
		},
	})
}

data "synology_config_backup" "this" {}

check "config_backup" {
  assert {
    condition     = data.synology_config_backup.this.enabled
    error_message = "Automatic configuration backup is off."
  }
}

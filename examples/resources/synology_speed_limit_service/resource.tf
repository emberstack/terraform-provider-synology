# Apply the rsync speed limits of users and groups.
resource "synology_speed_limit_service" "rsync" {
  service = "NetworkBackup"
  policy  = "enabled"
}

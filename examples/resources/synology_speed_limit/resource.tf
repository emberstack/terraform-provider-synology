# Limit the backup account's rsync transfers.
resource "synology_speed_limit" "backup_rsync" {
  principal_type = "user"
  name           = synology_user.backup.name
  service        = "NetworkBackup"
  policy         = "scheduled"

  # The two pairs of limits a schedule can choose between.
  upload_kbps          = 10240
  download_kbps        = 10240
  custom_upload_kbps   = 0
  custom_download_kbps = 0

  # 168 digits, one per hour of the week, as DSM's schedule editor stores
  # them; copy the value DSM shows after editing the schedule there.
  schedule = join("", [for hour in range(168) : "1"])
}

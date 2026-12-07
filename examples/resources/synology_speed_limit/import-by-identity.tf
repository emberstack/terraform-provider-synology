import {
  to = synology_speed_limit.backup_rsync
  identity = {
    principal_type = "user"
    name           = "backup-agent"
    service        = "NetworkBackup"
  }
}

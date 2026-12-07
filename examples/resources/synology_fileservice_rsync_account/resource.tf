variable "rsync_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "synology_fileservice_rsync_account" "backup" {
  user = "backup-agent"

  # Write-only: never stored in state or plan. Change the version to send a
  # new password.
  password_wo         = var.rsync_password
  password_wo_version = 1
}

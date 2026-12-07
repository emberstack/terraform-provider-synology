variable "backup_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "synology_user" "backup" {
  name        = "backup-agent"
  description = "Runs nightly backups"
  email       = "backup@example.com"

  # Write-only: never stored in state or plan. Change the version to send a
  # new password.
  password_wo         = var.backup_password
  password_wo_version = 1

  # Account settings are managed only while set here.
  cannot_change_password = true
}

# A contractor account that stops working at the end of its contract.
resource "synology_user" "contractor" {
  name                = "contractor"
  password_wo         = var.backup_password
  password_wo_version = 1
  expiration_date     = "2027-06-30"
}

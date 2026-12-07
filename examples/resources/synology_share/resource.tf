resource "synology_share" "docker" {
  name        = "docker"
  volume      = "/volume1"
  description = "Container configuration and data"
  recycle_bin = true

  # Managed only when set; left out, DSM's values are kept and shown.
  hide_unreadable = true
  copy_on_write   = true # set at creation only
  compression     = true
  quota_mb        = 512000 # 500 GB

  # Defaults to true: Terraform refuses to delete the shared folder and its
  # data.
  deletion_protection = true
}

# Wait for a file another system writes, and read its digest.
data "synology_filestation_path" "export" {
  path            = "/backup/export/latest.tar"
  wait_for_exists = true
  wait_timeout    = "10m"
  compute_md5     = true
}

# How much a folder holds, and whether the provider's account may write there.
data "synology_filestation_path" "media" {
  path                = "/media"
  compute_folder_size = true
  check_writable      = true
}

output "media_bytes" {
  value = data.synology_filestation_path.media.folder_size
}

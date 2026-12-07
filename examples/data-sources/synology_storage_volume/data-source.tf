data "synology_storage_volume" "main" {
  path = "/volume1"
}

output "volume1_file_system" {
  value = data.synology_storage_volume.main.fs_type
}

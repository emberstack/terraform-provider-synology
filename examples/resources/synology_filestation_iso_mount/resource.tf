resource "synology_filestation_folder" "tools" {
  path = "/${synology_share.vm.name}/tools"
}

# Mounts the image on the empty folder; its files show there, read-only.
resource "synology_filestation_iso_mount" "tools" {
  source      = synology_filestation_iso.tools.path
  mount_point = synology_filestation_folder.tools.path
  auto_mount  = true
}

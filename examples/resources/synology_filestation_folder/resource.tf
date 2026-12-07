resource "synology_filestation_folder" "app" {
  path = "/${synology_share.docker.name}/app"

  # Defaults to true. While false, an empty folder is deleted; with
  # force_destroy also true, the folder is deleted with everything in it.
  deletion_protection = true
  force_destroy       = false
}

# Folders and files inside refer to the parent's path, so that changing the
# parent's path moves them all in place.
resource "synology_filestation_folder" "data" {
  path = "${synology_filestation_folder.app.path}/data"
}

# real_path is the folder on its volume, such as /volume1/docker/app, for bind
# mounts.
output "app_path" {
  value = synology_filestation_folder.app.real_path
}

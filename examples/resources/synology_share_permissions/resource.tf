resource "synology_share_permissions" "docker" {
  share = synology_share.docker.name

  # Authoritative: any explicit permission on the shared folder not listed
  # here is removed. Leave a principal out to give it no explicit permission.
  users = {
    (synology_user.backup.name) = "read_only"
  }

  groups = {
    administrators                      = "read_write"
    (synology_group.docker_admins.name) = "read_write"
  }
}
